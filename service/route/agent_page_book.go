package route

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"service/agent"
	"service/model"
)

type pageBookAPI interface {
	Read(context.Context, int64, string) (agent.PageBook, error)
	Change(context.Context, int64, string, agent.BookCommand) (agent.PageBook, error)
	File(context.Context, int64, string, int, int) ([]byte, error)
}

// Older ordinary publications do not necessarily have a frozen source plan.
// Keep their existing tool intact. Only page editions need this private reader.
func newPageBookTool(base *agent.BuildDocumentTool, docs *model.AgentDocumentModel, artifacts *model.AgentArtifactModel, storage agent.ArtifactStorage) *agent.BuildDocumentTool {
	tool := *base
	tool.VerifyPlanGeometry = true
	tool.FindParent = docs.GetOwned
	tool.RawImageSource = func(ctx context.Context, userID, conversationID int64, artifactID string) ([]byte, error) {
		reader := agent.ArtifactImageReader{UserID: userID, ConversationID: conversationID, Artifacts: artifacts, Storage: storage}
		return reader.ReadRaw(ctx, userID, conversationID, artifactID)
	}
	return &tool
}

// Do not offer the editor or start a legacy draft sweep until both manual
// migrations and private storage are available. Ordinary PDF creation remains
// registered even when this optional service is unavailable.
func registerConfiguredPageBook(ctx context.Context, group *gin.RouterGroup, users *model.UserModel, tool *agent.BuildDocumentTool, pdfs *agent.COSProposalStorage, cfg agent.ProposalPDFConfig) *agent.PageBookService {
	if users == nil || users.DB == nil || tool == nil || !pdfs.Ready() {
		return nil
	}
	check, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	editions := model.NewAgentPageBookModel(users.DB)
	if err := editions.Ready(check); err != nil {
		log.Print("[甲第助手] 逐页方案册数据表未就绪，保留普通成册")
		return nil
	}
	root := os.Getenv("AGENT_PAGE_BOOK_ROOT")
	if root == "" {
		root = cfg.AssetRoot
	}
	books, err := agent.NewPageBookService(ctx, root, model.NewAgentQueryModel(users.DB), model.NewAgentTaskModel(users.DB), tool, cfg)
	if err != nil {
		log.Print("[甲第助手] 逐页排版环境不可用，保留普通成册")
		return nil
	}
	// SetArchive starts the legacy sweep even during the migration-only phase.
	books.SetArchive(editions, pdfs, cfg.PDFToPPM)
	if !registerMigratedPageBookRoutes(group, books, agentDownloadAuthorized(users)) {
		return nil
	}
	return books
}

func registerMigratedPageBookRoutes(group *gin.RouterGroup, svc pageBookAPI, authorized func(context.Context, int64) bool) bool {
	// An initial GET can claim an empty workspace ahead of a legacy draft on
	// another node. A local sweep cannot certify completion across the fleet.
	if os.Getenv("AGENT_PAGE_BOOK_MIGRATION_COMPLETE") != "1" {
		log.Print("[甲第助手] 逐页方案册仅迁移旧稿，暂不开放入口")
		return false
	}
	registerPageBookRoutes(group, svc, authorized)
	return true
}

func registerPageBookRoutes(group *gin.RouterGroup, svc pageBookAPI, authorized func(context.Context, int64) bool) {
	const base = "/runs/:task_no/page-book"
	limit := newAgentStreamLimiter(8, 3)
	fail := func(c *gin.Context, err error) {
		switch {
		case errors.Is(err, model.ErrAgentRunConflict):
			agentHTTPError(c, 409, "页面版本已变化或图文尚未齐备，请刷新后核对大纲")
		case errors.Is(err, model.ErrAgentRunInvalid):
			agentHTTPError(c, 400, "请核对页码、操作和文字")
		default:
			agentRunFailure(c, err)
		}
	}
	handle := func(c *gin.Context) {
		uid := agentAuthenticatedUser(c)
		if uid == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
		defer cancel()
		task := c.Param("task_no")
		var v agent.PageBook
		var err error
		if c.Request.Method == http.MethodPost {
			var cmd agent.BookCommand
			d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, agentAuthBodyLimit))
			d.DisallowUnknownFields()
			if c.ContentType() != "application/json" || d.Decode(&cmd) != nil || d.Decode(new(any)) != io.EOF || cmd.Revision < 1 {
				agentHTTPError(c, 400, "请检查方案册操作")
				return
			}
			v, err = svc.Change(ctx, uid, task, cmd)
		} else {
			v, err = svc.Read(ctx, uid, task)
		}
		if err != nil {
			fail(c, err)
			return
		}
		agentHTTPOK(c, v)
	}
	group.GET(base, handle)
	group.POST(base, handle)
	file := func(c *gin.Context) {
		uid := agentAuthenticatedUser(c)
		if uid == 0 {
			return
		}
		if !limit.acquire(uid) {
			agentHTTPError(c, 429, "正在读取方案页，请稍后重试")
			return
		}
		defer limit.release(uid)
		ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
		defer cancel()
		page, mode, field := 0, "application/pdf", "revision"
		if val := c.Param("page"); val != "" {
			n, e := strconv.Atoi(val)
			if e != nil || n < 1 || n > 256 {
				agentHTTPError(c, 400, "页码无效")
				return
			}
			page, mode, field = n, "image/png", "version"
		} else if authorized == nil || !authorized(ctx, uid) {
			agentHTTPError(c, 403, "请先完成手机号授权验证后再下载文档")
			return
		}
		values := c.QueryArray(field)
		if len(values) != 1 {
			agentHTTPError(c, 400, "请重新打开方案册")
			return
		}
		version, e := strconv.Atoi(values[0])
		if e != nil || version < 1 {
			agentHTTPError(c, 400, "请重新打开方案册")
			return
		}
		data, e := svc.File(ctx, uid, c.Param("task_no"), page, version)
		if e != nil {
			fail(c, e)
			return
		}
		// Re-check after the private read in case eligibility changed in flight.
		if page == 0 && (!authorized(ctx, uid) || ctx.Err() != nil) {
			agentHTTPError(c, 403, "请先完成手机号授权验证后再下载文档")
			return
		}
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(200, mode, data)
	}
	group.GET(base+"/pages/:page", file)
	group.GET(base+"/pdf", file)
}
