package route

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/gin-gonic/gin"
	"service/agent"
	"service/component"
	"service/config"
	"service/model"
	"service/processor"
)

// readyProposalPDFConfig proves the local dependencies before exposing a tool
// that may be reached only after paid drawing work has completed.
func readyProposalPDFConfig(config agent.ProposalPDFConfig) (agent.ProposalPDFConfig, error) {
	if err := proposalExecutable(config.PythonPath); err != nil {
		return config, err
	}
	if err := proposalReadableFile(config.ScriptPath); err != nil {
		return config, err
	}
	pdftoppm := config.PDFToPPM
	if pdftoppm == "" {
		var err error
		pdftoppm, err = exec.LookPath("pdftoppm")
		if err != nil {
			return config, fmt.Errorf("proposal PDF preflight unavailable")
		}
		pdftoppm, err = filepath.Abs(pdftoppm)
		if err != nil {
			return config, fmt.Errorf("proposal PDF preflight path invalid")
		}
	}
	if err := proposalExecutable(pdftoppm); err != nil {
		return config, fmt.Errorf("proposal PDF preflight unavailable")
	}
	config.PDFToPPM = pdftoppm
	assetRoot := config.AssetRoot
	if assetRoot == "" {
		assetRoot = os.TempDir()
	}
	if !filepath.IsAbs(assetRoot) {
		return config, fmt.Errorf("proposal asset root is not absolute")
	}
	probe, err := os.MkdirTemp(assetRoot, "jdlg-agent-proposal-assets-")
	if err != nil {
		return config, fmt.Errorf("proposal asset root unavailable: %w", err)
	}
	defer os.RemoveAll(probe)
	info, err := os.Stat(probe)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		if err == nil {
			err = os.ErrPermission
		}
		return config, fmt.Errorf("proposal asset root is not private: %w", err)
	}
	if err := os.Remove(probe); err != nil {
		return config, fmt.Errorf("proposal asset root cleanup failed: %w", err)
	}
	config.AssetRoot = assetRoot
	if err := agent.CheckProposalPDFRuntime(context.Background(), config); err != nil {
		return config, fmt.Errorf("proposal runtime check failed")
	}
	return config, nil
}

func proposalExecutable(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("proposal python is not absolute")
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("proposal python unavailable: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("proposal python is not executable")
	}
	return nil
}

func proposalReadableFile(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("proposal renderer script is not absolute")
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("proposal renderer script unavailable: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("proposal renderer script is not a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("proposal renderer script unreadable: %w", err)
	}
	return file.Close()
}

// RegisterRoutes 注册所有路由
func RegisterRoutes(r *gin.Engine, authProcessor *processor.AuthProcessor,
	codeSessionModel *model.CodeSessionRedisModel,
	userModel *model.UserRedisModel,
	pricingModel *model.AIPricingModel,
	taskModel *model.AITaskModel,
	apiConfigModel *model.AIAPIConfigModel,
	templateModel *model.TemplateModel,
	inspirationModel *model.InspirationAssetModel,
	templateCategoryModel *model.TemplateCategoryModel,
	templateSquareConfigModel *model.TemplateSquareConfigModel,
	templateUnlockModel *model.TemplateUnlockModel,
	templateLikeModel *model.TemplateLikeModel,
	templateCommentModel *model.TemplateCommentModel,
	templateShareModel *model.TemplateShareModel,
	userProfileModel *model.UserProfileModel,
	stoneRecordModel *model.StoneRecordModel,
	userOrderModel *model.UserOrderModel,
	inviteRelationModel *model.InviteRelationModel,
	userInviteCodeModel *model.UserInviteCodeModel,
	featuredCaseGroupModel *model.FeaturedCaseGroupModel,
	utilityToolModel *model.UtilityToolModel,
	aiToolModel *model.AIToolModel,
	rechargeConfigModel *model.RechargeConfigModel,
	membershipPlanModel *model.MembershipPlanModel,
	userMembershipModel *model.UserMembershipModel,
	supportTicketModel *model.SupportTicketModel,
	customerServiceModel *model.CustomerServiceModel,
	videoTaskModel *model.AIVideoTaskModel,
	certificationApplicationModel *model.CertificationApplicationModel,
	designerReviewModel *model.DesignerReviewModel,
	designerFollowModel *model.DesignerFollowModel,
	buildingCodeDocumentModel *model.BuildingCodeDocumentModel,
	contentAuditModel *model.AIContentAuditModel,
	buildingCodeChatModel *model.BuildingCodeChatModel,
	cfg *config.Config) func() {
	reportContext, stopReports := context.WithCancel(context.Background())
	// 管理端操作审计写入器（在下方管理路由块内初始化，停止时冲刷）
	var auditWriter *model.AuditWriter
	// 虚拟支付补偿任务：随服务关闭先停，避免 tick 与 DB/Redis 关闭赛跑
	var virtualPayCompensator *VirtualPayCompensator
	stopWithdrawals := func() {}
	stopPhase3 := func() {}
	stopImports := func() {}
	var closePublicReaders func()
	stopStudio := func() {}
	stopPolish := func() {}
	stopAgentAttachments := func() {}
	stopAgentRuns := func() {}
	stopAgentNotifications := func() {}
	reportModule, reportErr := NewReportModule(reportContext, component.GetDB(), cfg)
	if reportErr != nil {
		log.Printf("[report] error module=disabled reason=readiness_check_failed")
	}
	if reportModule != nil {
		go reportModule.Run(reportContext)
	}
	// 健康检查
	r.GET("/ping", func(c *gin.Context) {
		c.JSON(200, gin.H{
			"code": 0,
			"msg":  "ok",
		})
	})

	// API v1路由组
	v1 := r.Group("/api/v1")
	{
		// 用户DB模型（共用）
		userDBModel := model.NewUserModel(component.GetDB())
		// 旧小程序仍可请求公开业务路由，因此服务端在所有小程序路由注册前统一守门。
		// MINIPROGRAM_PROFILE_GATE=off 可临时放开（配套小程序正式发版前的止血开关）。
		for _, gateMiddleware := range miniprogramProfileGateMiddlewares(
			TokenAuthRequired(codeSessionModel),
			miniprogramProfileLoaderFromModel(userProfileModel),
		) {
			v1.Use(gateMiddleware)
		}
		RegisterMiniWorkbenchAuthorizationRoutes(v1, userDBModel, codeSessionModel)
		trackingService := RegisterTrackingRoutes(v1, userDBModel, codeSessionModel, customerServiceModel)
		// A WeChat login is the moment an account and its signed-out visits meet.
		wireWechatIdentityClaim(authProcessor, trackingService.ClaimWechatIdentity)
		aiVideoStudioStore := model.NewAIVideoStudioStore(userDBModel.DB)
		aiVideoStudioMediaStore := model.NewAIVideoStudioMediaStore(userDBModel.DB)
		polishService := newStudioPolishService(aiVideoStudioStore, aiVideoStudioMediaStore, apiConfigModel, cfg)
		if err := aiVideoStudioStore.InitTables(); err != nil {
			log.Printf("[AI视频工作台] initialization failed operation=core_schema err_type=%T", err)
		} else if err := aiVideoStudioStore.InitExecutionTables(); err != nil {
			log.Printf("[AI视频工作台] initialization failed operation=execution_schema err_type=%T", err)
		} else if err := aiVideoStudioStore.InitWorkerTables(); err != nil {
			log.Printf("[AI视频工作台] initialization failed operation=worker_schema err_type=%T", err)
		} else if err := aiVideoStudioMediaStore.InitTable(); err != nil {
			log.Printf("[AI视频工作台] initialization failed operation=media_schema err_type=%T", err)
		} else {
			stopStudio = startStudioWorker(reportContext, aiVideoStudioStore, aiVideoStudioMediaStore)
			stopPolish = startStudioPolishWorker(reportContext, polishService)
		}
		registerAIVideoStudioMediaContentRoute(v1, aiVideoStudioMediaStore, trackingService)
		stopImports = registerContentImports(reportContext, v1, trackingService, userDBModel, codeSessionModel, cfg)
		costShareStore := model.NewCostEstimateShareRedisModel(component.GetRedis())
		trackingService.ResolvePublicSnapshot = makeTrackingCostSnapshotResolver(costShareStore)
		registerShareWebRoutes(r, v1, trackingService, newTrackingWechatAPI(miniprogramCredentials()), userDBModel, codeSessionModel)
		userFavoriteModel := model.NewUserFavoriteModel(component.GetDB())
		_ = userFavoriteModel.InitTable()
		// These two pools of prepared statements belong to the models created
		// here, not the separate account model created by main.
		closePublicReaders = func() {
			if err := errors.Join(userDBModel.CloseSquareStatements(), userFavoriteModel.CloseSquareStatements()); err != nil {
				log.Printf("[public-pages] operation=close_statements error_type=%T", err)
			}
		}
		setSharedTemplateSquareConfigModel(templateSquareConfigModel)

		// 小程序API
		miniprogram := v1.Group("/miniprogram")
		stopPhase3 = registerPhase3Notifications(reportContext, v1, miniprogram, trackingService, userDBModel, codeSessionModel)
		RegisterMiniprogramRoutes(miniprogram, authProcessor, codeSessionModel, userModel, stoneRecordModel, inviteRelationModel, userDBModel, userInviteCodeModel, userProfileModel, aiToolModel, templateSquareConfigModel)
		RegisterAIPublicRoutes(miniprogram, pricingModel)
		// 签到接口（简化token认证）
		checkinModel := model.NewCheckinModel(component.GetDB())
		RegisterCheckinRoutes(miniprogram, codeSessionModel, checkinModel, userModel, stoneRecordModel)
		// AI接口（需要token验证；封禁账号持旧 token 也一律拦截）
		miniprogramAI := miniprogram.Group("")
		miniprogramAI.Use(TokenAuthRequired(codeSessionModel))
		miniprogramAI.Use(MiniprogramBannedBlock(userDBModel))
		agentAttachmentStorage := agent.NewCOSAttachmentStorage(component.GetCOSClient(), cfg)
		agentAttachments := agent.NewAttachmentService(model.NewAgentAttachmentModel(userDBModel.DB), agentAttachmentStorage)
		registerAgentAttachmentRoutes(miniprogramAI.Group("/agent"), agentAttachments)
		agentModels := agent.NewCatalogService(model.NewAgentCatalogModel(userDBModel.DB), model.NewAgentProviderModel(userDBModel.DB))
		registerAgentModelRoutes(miniprogramAI.Group("/agent"), agentModels)
		agentCipher, _ := agent.RunContextCipherFromEnvironment()
		agentRuns := model.NewAgentRunModel(userDBModel.DB)
		agentArtifacts := model.NewAgentArtifactModel(userDBModel.DB)
		agentDraw := component.NewAIDrawService(model.NewAIDrawStore(userDBModel.DB))
		// The registry owns what the model may call. Empty AGENT_TOOLS_ENABLED
		// offers only the shipped image tool, so the default behaviour is
		// unchanged. Further tools are registered and enabled by name.
		agentTools := agent.NewToolRegistry()
		if err := agentTools.Register(agent.NewImageToolRuntime(agentDraw, agentArtifacts), agent.ImageToolSpec()); err != nil {
			log.Printf("[甲第助手] 图片工具注册失败，新任务将没有生图能力: %v", err)
		}
		var pageBooks *agent.PageBookService
		agentDocuments := model.NewAgentDocumentModel(userDBModel.DB)
		agentPDFs := agent.NewCOSProposalStorage(component.GetCOSClient(), cfg)
		agentInternalAssets := agent.NewCOSInternalAssetStorage(component.GetCOSClient(), cfg)
		enabledTools := agent.EnabledToolsFromEnvironment()
		if enabledTools["read_document"] {
			if gs := os.Getenv("AGENT_PDF_GS"); gs != "" {
				renderer, err := component.NewGhostscriptPageRenderer(gs)
				if err != nil {
					log.Printf("[甲第助手] Ghostscript 配置无效，拆分文档工具不可用: %v", err)
				} else {
					docTool := agent.NewReadDocumentTool(renderer)
					docTool.PDF = func(ctx context.Context, userID int64, attachmentID string) (agent.AttachmentInput, error) {
						return agentAttachments.Read(ctx, userID, attachmentID)
					}
					if err := agentTools.Register(docTool, agent.ReadDocumentToolSpec()); err != nil {
						log.Printf("[甲第助手] 拆分文档工具注册失败: %v", err)
					}
				}
			} else {
				log.Printf("[甲第助手] AGENT_PDF_GS 未配置，拆分文档工具不可用")
			}
		}
		if enabledTools["analyze_plan"] {
			if err := agentTools.Register(agent.NewAnalyzePlanTool(), agent.AnalyzePlanToolSpec()); err != nil {
				log.Printf("[甲第助手] 识别平面图工具注册失败: %v", err)
			}
		}
		if enabledTools["save_section"] {
			if err := agentTools.Register(agent.NewSaveSectionTool(), agent.SaveSectionToolSpec()); err != nil {
				log.Printf("[甲第助手] 保存章节工具注册失败: %v", err)
			}
		}
		if enabledTools["build_document"] || enabledTools["build_report"] {
			proposalConfig := agent.ProposalPDFConfig{
				PythonPath: os.Getenv("AGENT_PROPOSAL_PYTHON"), ScriptPath: os.Getenv("AGENT_PROPOSAL_SCRIPT"),
				PDFToPPM: os.Getenv("AGENT_PROPOSAL_PDFTOPPM"),
				FontDir:  os.Getenv("AGENT_PROPOSAL_FONT_DIR"), AssetRoot: os.Getenv("AGENT_PROPOSAL_ASSET_ROOT"),
			}
			proposalConfig, err := readyProposalPDFConfig(proposalConfig)
			if err != nil {
				log.Printf("[甲第助手] 方案册本地依赖不可用，汇编文档工具不注册")
			} else {
				renderer, err := agent.NewProposalPDFRenderer(proposalConfig)
				if err != nil {
					log.Printf("[甲第助手] 方案册渲染器配置无效，汇编文档工具不可用")
				} else {
					publisher := &agent.ProposalPublisher{
						Objects: agentPDFs, Documents: agentDocuments,
						PDFToPPM: proposalConfig.PDFToPPM,
					}
					if enabledTools["build_report"] {
						report := agent.NewBuildReportTool(renderer)
						report.FindPublished, report.Publish = agentDocuments.FindByRun, publisher.Publish
						if err := agent.CheckReportPDFRuntime(context.Background(), proposalConfig); err != nil {
							log.Printf("[甲第助手] 通用 PDF 自检失败，报告工具不注册")
						} else if err := agentTools.Register(report, agent.BuildReportToolSpec()); err != nil {
							log.Printf("[甲第助手] 通用报告工具注册失败: %v", err)
						}
					}
					if enabledTools["build_document"] {
						buildTool := agent.NewBuildDocumentTool(renderer)
						buildTool.AssetRoot = proposalConfig.AssetRoot
						buildTool.InternalAssets = agentInternalAssets
						buildTool.VerifyPlanGeometry = true
						artifactModel := model.NewAgentArtifactModel(userDBModel.DB)
						artifactStore := agent.NewCOSArtifactStorage(component.GetCOSClient(), cfg)
						// The image reader is per-request; the tool resolves ownership at
						// render time through TaskClaim, so bind it in Advance instead.
						buildTool.ImageSource = func(ctx context.Context, userID, conversationID int64, artifactID string) ([]byte, error) {
							return (&agent.ArtifactImageReader{UserID: userID, ConversationID: conversationID, Artifacts: artifactModel, Storage: artifactStore}).Read(ctx, userID, conversationID, artifactID)
						}
						buildTool.RawImageSource = func(ctx context.Context, userID, conversationID int64, artifactID string) ([]byte, error) {
							return (&agent.ArtifactImageReader{UserID: userID, ConversationID: conversationID, Artifacts: artifactModel, Storage: artifactStore}).ReadRaw(ctx, userID, conversationID, artifactID)
						}
						if err := agentTools.Register(agent.NewSpatialReviewTool(buildTool.ImageSource), agent.SpatialReviewToolSpec()); err != nil {
							log.Printf("[甲第助手] 空间核验工具注册失败 %v", err)
						} else {
							enabledTools["review_space"] = true
						}
						buildTool.FindPublished = agentDocuments.FindAnyByRun
						buildTool.FindParent = agentDocuments.GetOwned
						buildTool.Publish = publisher.Publish
						if err := agentTools.Register(buildTool, agent.BuildDocumentToolSpec()); err != nil {
							log.Printf("[甲第助手] 汇编文档工具注册失败: %v", err)
						} else {
							bookTool := newPageBookTool(buildTool, agentDocuments, artifactModel, artifactStore)
							pageBooks = registerConfiguredPageBook(reportContext, miniprogramAI.Group("/agent"), userDBModel, bookTool, agentPDFs, proposalConfig)
						}
					}
				}
			}
		}
		if enabledTools["create_style"] {
			styleTool := agent.NewCreateStyleTool()
			styleTool.StyleRef = func(ctx context.Context, userID int64, attachmentID string) (agent.AttachmentInput, error) {
				return agentAttachments.Read(ctx, userID, attachmentID)
			}
			if err := agentTools.Register(styleTool, agent.CreateStyleToolSpec()); err != nil {
				log.Printf("[甲第助手] 确定风格工具注册失败: %v", err)
			}
		}
		projectResolver := newAgentProjectBindingResolver(trackingService, userDBModel)
		projectContexts := agent.NewProjectContextService(model.NewAgentProjectContextModel(userDBModel.DB))
		projectContexts.SetProjectResolver(projectResolver)
		runSources := agent.NewRunSourceService()
		if enabledTools["search_templates"] {
			runSources.Templates = templateModel
			if err := agentTools.Register(agent.NewSearchTemplatesTool(templateModel), agent.SearchTemplatesToolSpec()); err != nil {
				log.Printf("[甲第助手] 模板搜索工具注册失败: %v", err)
			}
		}
		if enabledTools["search_project_notes"] {
			if err := agentTools.Register(agent.NewSearchProjectNotesTool(projectContexts), agent.SearchProjectNotesToolSpec()); err != nil {
				log.Printf("[甲第助手] 项目笔记工具注册失败: %v", err)
			}
			registerAgentProjectRoutes(miniprogramAI.Group("/agent"), projectContexts, projectResolver)
			runSources.Projects = projectContexts
			registerAgentPersonalRoutes(miniprogramAI.Group("/agent"), projectContexts)
		}
		enabledNames := agent.EnabledToolNames(enabledTools)
		if enabledTools["review_space"] {
			enabledNames = append(enabledNames, "review_space")
		}
		agentTools.Enable(enabledNames...)
		agentRunService := agent.NewRunService(agentRuns, agentModels, agentCipher, agentTools)
		agentRunService.Sources = runSources
		if enabledTools["search_project_notes"] {
			agentRunService.SetProjectResolver(projectResolver)
		}
		registerAgentRunRoutes(miniprogramAI.Group("/agent"), agentRunService)
		agentNotices := newAgentNotifications(reportContext, userDBModel.DB, miniprogramCredentials())
		registerAgentNotificationRoutes(miniprogramAI.Group("/agent"), agentNotices)
		stopAgentNotifications = startAgentNotifications(reportContext, agentNotices)
		agentQueryRepo := model.NewAgentQueryModel(userDBModel.DB)
		agentArtifactStorage := agent.NewCOSArtifactStorage(component.GetCOSClient(), cfg)
		agentQueries := agent.NewQueryService(agentQueryRepo, agentAttachmentStorage, agentArtifactStorage, agentTools)
		agentQueries.Sources = runSources
		agentQueries.PageBooks = pageBooks
		agentQueries.SetDocuments(agentDocuments)
		registerAgentQueryRoutes(miniprogramAI.Group("/agent"), agentQueries)
		registerAgentPlanRoutes(miniprogramAI.Group("/agent"), agent.PlanReviewService{Repo: agentQueryRepo, Assets: agentInternalAssets},
			agent.DeliverableService{Queries: agentQueries, Assets: agentInternalAssets, Images: agentArtifactStorage, PDF: agentPDFs, Docs: agentDocuments}, agentDownloadAuthorized(userDBModel))
		agentQueries.PlanReviewEnabled = true
		materialCheck := agent.NewMaterialChecker(agentQueryRepo, agentAttachmentStorage, agentArtifactStorage)
		materialLimit := newAgentStreamLimiter(2, 1)
		registerAgentMaterialRoute(miniprogramAI.Group("/agent"), materialCheck, materialLimit)
		registerConfiguredMaterialPreview(miniprogramAI.Group("/agent"), materialCheck, materialLimit, userDBModel)
		registerConfiguredMaterialHistory(miniprogramAI.Group("/agent"), materialCheck, userDBModel, cfg)
		registerAgentDocumentDownloadRoutes(miniprogramAI.Group("/agent"), agentDocuments, userProfileModel, agentPDFs)
		agentWorker := agent.NewRunProcessor(agentRuns, agentModels, agentAttachments, agentCipher, model.NewAgentUsageModel(userDBModel.DB), agentTools)
		agentWorker.Sources = runSources
		agentWorker.RequireRoomWorkflow = true
		agentWorker.RoomDeliveryDir = os.Getenv("AGENT_ROOM_DELIVERY_DIR")
		if enabledTools["search_project_notes"] {
			agentWorker.ProjectContext = projectContexts.ModelContext
		}
		agentWorker.Tasks = model.NewAgentTaskModel(userDBModel.DB)
		agentWorker.DesignPrice = func(ctx context.Context, scene string) (int64, error) {
			var unit int64
			err := userDBModel.DB.QueryRowContext(ctx, "SELECT stones FROM ai_pricing WHERE scene=?", scene).Scan(&unit)
			return unit, err
		}
		if enabledTools["review_space"] {
			agentRunService.SetSpatialPrice(agentWorker.DesignPrice)
			agentQueries.SetSpatialPrice(agentWorker.DesignPrice)
		}
		agentWorker.Assets = agentInternalAssets
		stopAgentRuns = startAgentRunProcessor(reportContext, userDBModel.DB, agentWorker, agentCipher)
		stopAgentAttachments = startAgentAttachmentCleanup(reportContext, agentAttachments)
		RegisterReportRoutes(miniprogram, miniprogramAI, v1, reportModule)
		RegisterAIRoutes(miniprogramAI, codeSessionModel, userModel, pricingModel, taskModel, stoneRecordModel, userOrderModel, inviteRelationModel, aiToolModel, templateModel, templateUnlockModel)
		RegisterRuralVillaDesignRoutes(miniprogramAI, codeSessionModel, userModel, pricingModel, taskModel, stoneRecordModel, userOrderModel, inviteRelationModel)
		RegisterAllroundDesignRoutes(miniprogramAI, codeSessionModel, userModel, pricingModel, taskModel, stoneRecordModel, userOrderModel, inviteRelationModel)
		RegisterBuildingReplacementRoutes(miniprogramAI, codeSessionModel, userModel, pricingModel, taskModel, stoneRecordModel, userOrderModel, inviteRelationModel)
		RegisterParentChildDesignRoutes(miniprogramAI, codeSessionModel, userModel, pricingModel, taskModel, stoneRecordModel, userOrderModel, inviteRelationModel)
		// AI造价接口（需要token验证）
		RegisterAICostRoutes(miniprogramAI, codeSessionModel, userModel, pricingModel, taskModel, stoneRecordModel, userOrderModel, inviteRelationModel, cfg)
		costShareAuth := miniprogram.Group("")
		costShareAuth.Use(costEstimateShareBodyLimit(), TokenAuthRequired(codeSessionModel), MiniprogramBannedBlock(userDBModel))
		RegisterCostEstimateShareRoutes(miniprogram, costShareAuth, costShareStore)
		renovationCostShareAuth := miniprogram.Group("")
		renovationCostShareAuth.Use(renovationCostShareBodyLimit(), TokenAuthRequired(codeSessionModel), MiniprogramBannedBlock(userDBModel))
		RegisterRenovationCostShareRoutes(renovationCostShareAuth, costShareStore)
		// AI任务信息接口（需要token验证）
		RegisterAITaskInfoRoutes(miniprogramAI, codeSessionModel, taskModel)
		// AI流式聊天接口（需要token验证）
		RegisterAIChatStreamRoute(miniprogramAI, codeSessionModel, userModel, pricingModel, apiConfigModel, cfg)
		registerWorkbenchWritingRoute(v1, codeSessionModel, userDBModel, userModel, pricingModel, apiConfigModel, cfg, trackingService.Config.Tenant)
		// AI意图识别流式接口（需要token验证）
		RegisterAIIntentStreamRoute(miniprogramAI, codeSessionModel, cfg)
		// AI提示词优化接口（需要token验证+会员）
		RegisterPromptOptimizeRoute(miniprogramAI, codeSessionModel, userMembershipModel, cfg)
		RegisterBuildingCodeRoutes(miniprogramAI, buildingCodeDocumentModel, buildingCodeChatModel, userModel, pricingModel, cfg)
		RegisterCustomerServiceRoutes(miniprogramAI, customerServiceModel, trackingService)
		// 任务状态轮询接口（需要token验证）
		RegisterTaskStatusRoute(miniprogramAI, codeSessionModel, userModel, pricingModel, taskModel, videoTaskModel, stoneRecordModel, aiToolModel, cfg)
		// AI 生成视频：发起、轮询、查询（结果存自家 OSS）
		RegisterAIVideoRoutes(miniprogramAI, codeSessionModel, userModel, pricingModel, stoneRecordModel, videoTaskModel, supportTicketModel, cfg)
		RegisterAIVideoStudioRoutes(miniprogramAI, aiVideoStudioStore, aiVideoStudioMediaStore, trackingService, userDBModel, polishService)
		// 微信支付：JSAPI 预支付（需 token）、提现（需 token）、支付结果回调（v1 组下无需 token，含认证费回调）
		RegisterWechatPayRoutes(miniprogramAI, v1, cfg, userOrderModel, stoneRecordModel, userModel, userDBModel, certificationApplicationModel, membershipPlanModel, userMembershipModel)
		stopWithdrawals = newWithdrawalProcessor(cfg, certificationApplicationModel, userOrderModel, userModel, stoneRecordModel).start(reportContext)
		// 虚拟支付：小程序端 prepare 下单（需 token），confirm/补偿/推送由后续阶段补齐
		xpayMessageLogModel := model.NewXPayMessageLogModel(component.GetDB())
		sessionKeyModel := model.NewSessionKeyRedisModel(component.GetRedis())
		wechatCoinCalibrationModel := model.NewWechatCoinCalibrationModel(component.GetDB())
		pricingConfigModel := model.NewPricingConfigModel(component.GetDB())
		wechatOrderEvidenceModel := model.NewWechatOrderEvidenceModel(component.GetDB())
		avatarReviewer := newProfileAvatarReviewer(cfg, userDBModel.DB, component.GetRedis())
		virtualPayDeps := VirtualPayDeps{
			UserDBModel:                userDBModel,
			ReceiveAvatarReview:        avatarReviewer.receive,
			UserOrderModel:             userOrderModel,
			UserModel:                  userModel,
			StoneRecordModel:           stoneRecordModel,
			MembershipPlanModel:        membershipPlanModel,
			UserMembershipModel:        userMembershipModel,
			CertificationModel:         certificationApplicationModel,
			XPayMessageLogModel:        xpayMessageLogModel,
			SessionKeyModel:            sessionKeyModel,
			WechatCoinCalibrationModel: wechatCoinCalibrationModel,
			SupportTicketModel:         supportTicketModel,
			PricingConfigModel:         pricingConfigModel,
			WechatOrderEvidenceModel:   wechatOrderEvidenceModel,
		}
		if reportModule != nil {
			virtualPayDeps.ReportService = reportModule.Service
		}
		RegisterVirtualPayRoutes(miniprogramAI, cfg, userOrderModel, virtualPayDeps)
		// 启动补偿任务：每 60s 扫描卡 pending 的虚拟支付订单，主动推进发货
		virtualPayCompensator = NewVirtualPayCompensator(cfg, virtualPayDeps)
		virtualPayCompensator.Start()
		// 微信消息推送统一入口（v1 组下无需 token；验签解密 + 幂等去重 + 业务分发）
		RegisterWXMsgRoutes(v1, cfg, virtualPayDeps)
		// 认证申请（个人设计师/企业）：提交时支付认证费，支付成功后工单进入管理员审核
		RegisterCertificationRoutes(miniprogramAI, cfg, virtualPayDeps)
		// 用户数据接口（简化token认证，不需要签名参数）
		RegisterUserDataRoutes(miniprogram, codeSessionModel, userModel, pricingModel, taskModel, videoTaskModel, stoneRecordModel, userOrderModel, inviteRelationModel, userDBModel, templateModel, userProfileModel, userInviteCodeModel, certificationApplicationModel, designerReviewModel, designerFollowModel, aiToolModel, cfg)
		// 模板接口（公开接口，部分需要token验证）
		RegisterTemplateRoutes(miniprogram, templateModel, templateCategoryModel, templateSquareConfigModel, templateUnlockModel, templateLikeModel, templateCommentModel, templateShareModel, codeSessionModel, userModel, pricingModel, stoneRecordModel, userOrderModel, userProfileModel, userMembershipModel, userDBModel, featuredCaseGroupModel, taskModel, aiToolModel)
		registerTemplateRecentViewsRoute(miniprogram, templateModel, trackingService)
		RegisterInspirationRoutes(miniprogram, inspirationModel)
		RegisterFavoriteRoutes(miniprogram, codeSessionModel, userFavoriteModel, templateLikeModel, templateModel, inspirationModel, aiToolModel, userProfileModel, userDBModel, trackingService)
		// 用户信息修改接口
		RegisterUserProfileRoutes(miniprogram, codeSessionModel, userDBModel, userProfileModel, avatarReviewer)
		// 充值配置接口（公开接口）
		RegisterRechargeConfigRoutes(miniprogram, rechargeConfigModel, membershipPlanModel, pricingConfigModel, cfg)
		RegisterMembershipRoutes(miniprogram, codeSessionModel, membershipPlanModel, userMembershipModel, userOrderModel)
		RegisterAIToolRoutes(miniprogram, aiToolModel)
		RegisterPublicCustomerServiceRoutes(miniprogram, customerServiceModel)

		// 管理后台API
		management := v1.Group("/management")
		// 登录接口不需要认证
		RegisterManagementRoutes(management, authProcessor, userDBModel, userModel, userProfileModel, stoneRecordModel)

		// 需要认证的管理接口
		managementAuth := management.Group("")
		managementAuth.Use(AuthRequired, ManagementAccessRequired(userDBModel))

		// 操作审计（阶段 A）：记录所有写操作；建表 fail-soft（启动迁移白名单也会建）
		managementAuditModel := model.NewManagementAuditModel(userDBModel.DB)
		if err := managementAuditModel.InitTable(); err != nil {
			log.Printf("[审计] 初始化操作审计表失败（审计写入将丢失，请人工核查）: %v", err)
		}
		auditWriter = model.NewAuditWriter(managementAuditModel, 256)
		managementAuth.Use(ManagementAuditRecorder(auditWriter))
		RegisterManagementAuditRoutes(managementAuth, managementAuditModel)
		RegisterWorkbenchOrganizationRoutes(managementAuth, model.NewWorkbenchOrganizationModel(userDBModel.DB))
		RegisterCRMManagementRoutes(managementAuth, userDBModel)
		RegisterDashboardManagementRoutes(managementAuth, userDBModel, customerServiceModel)
		// AI 定价版本表（调价留痕）：历史不可用时拒绝调价
		pricingVersionModel := model.NewAIPricingVersionModel(userDBModel.DB)
		if err := pricingVersionModel.InitTable(); err != nil {
			log.Printf("[AI运营] 初始化定价版本表失败（未能记录历史时将拒绝调价，请人工核查）: %v", err)
		}
		// AI 告警设置表：建表 fail-soft，失败则告警用默认阈值
		aiOpsSettingsModel := model.NewAIOpsSettingsModel(userDBModel.DB)
		if err := aiOpsSettingsModel.InitTable(); err != nil {
			log.Printf("[AI运营] 初始化告警设置表失败（告警将使用默认阈值）: %v", err)
		}
		RegisterAIManagementRoutes(managementAuth, pricingModel, apiConfigModel, pricingVersionModel)
		registerAgentModelManagementRoutes(managementAuth, agentModels)
		RegisterAIVideoStudioManagementRoutes(managementAuth, aiVideoStudioStore, trackingService, polishService)
		RegisterAIOverviewManagementRoutes(managementAuth, taskModel, videoTaskModel, pricingModel, pricingVersionModel, aiToolModel, supportTicketModel, aiOpsSettingsModel)
		// 内容抽检（4a）：模型在 main.go 初始化并注入 processor；nil 安全（建表失败时接口返回空）
		RegisterAIContentAuditManagementRoutes(managementAuth, contentAuditModel)
		RegisterAITaskManagementRoutes(managementAuth, pricingModel, taskModel, videoTaskModel, supportTicketModel)
		RegisterUserWorkbenchManagementRoutes(managementAuth, userDBModel, userModel, userProfileModel, stoneRecordModel, userOrderModel, userMembershipModel, taskModel, videoTaskModel, pricingModel)
		RegisterOrderManagementRoutes(managementAuth, userOrderModel, userDBModel, certificationApplicationModel, userMembershipModel, supportTicketModel, wechatCoinCalibrationModel, wechatOrderEvidenceModel)
		RegisterPricingManagementRoutes(managementAuth, pricingConfigModel, cfg)
		RegisterVirtualPayManagementRoutes(managementAuth, cfg, virtualPayDeps)
		RegisterDesignerManagementRoutes(managementAuth, userDBModel, templateModel, userProfileModel, certificationApplicationModel, stoneRecordModel, userOrderModel, designerReviewModel, designerFollowModel)
		RegisterBuildingCodeManagementRoutes(managementAuth, buildingCodeDocumentModel, cfg)
		RegisterDistributionManagementRoutes(managementAuth, userDBModel, inviteRelationModel, userInviteCodeModel, stoneRecordModel, userOrderModel)
		RegisterContentAnalyticsManagementRoutes(managementAuth, templateModel)
		registerContentPropagationManagement(managementAuth.Group("/content-analytics"), userDBModel.DB)
		RegisterRiskControlManagementRoutes(managementAuth, userDBModel)
		RegisterReportCenterManagementRoutes(managementAuth, userDBModel)
		RegisterTemplateManagementRoutes(managementAuth, templateModel, templateCategoryModel, templateSquareConfigModel, featuredCaseGroupModel, templateCommentModel)
		RegisterInspirationManagementRoutes(managementAuth, inspirationModel)
		RegisterUtilityToolManagementRoutes(managementAuth, utilityToolModel)
		RegisterAIToolManagementRoutes(managementAuth, aiToolModel, taskModel)
		RegisterRechargeConfigManagementRoutes(managementAuth, rechargeConfigModel)
		RegisterMembershipManagementRoutes(managementAuth, membershipPlanModel, userMembershipModel)
		RegisterMembershipOperationsManagementRoutes(managementAuth, userDBModel, userProfileModel, userMembershipModel, userOrderModel)
		// 账号合并向导：只读预检（执行走 DBA 定制流程，不在管理端开放）
		RegisterUserMergeManagementRoutes(managementAuth, userDBModel)
		RegisterSupportTicketManagementRoutes(managementAuth, supportTicketModel)
		RegisterCustomerLeadManagementRoutes(managementAuth, customerServiceModel)
		// 认证工单管理：列表、详情、审核（通过/拒绝），通过后更新用户 can_withdraw
		RegisterCertificationManagementRoutes(managementAuth, certificationApplicationModel, userDBModel, userProfileModel)
		registerCertificationWechatRefundLookup(managementAuth, cfg, userOrderModel, certificationApplicationModel)

		// 小程序实用工具接口（公开接口）
		RegisterUtilityToolRoutes(miniprogram, utilityToolModel)
	}
	return func() {
		stopAgentNotifications()
		stopAgentRuns()
		stopAgentAttachments()
		stopPolish()
		stopStudio()
		stopImports()
		stopPhase3()
		stopWithdrawals()
		virtualPayCompensator.Stop()
		stopReports()
		auditWriter.Stop()
		closePublicReaders()
	}
}

// wireWechatIdentityClaim lets a WeChat login fold the visits its account made
// while signed out. Another login strategy is left untouched.
func wireWechatIdentityClaim(auth *processor.AuthProcessor, claim func(context.Context, string, int64) error) bool {
	if auth == nil || claim == nil {
		return false
	}
	strategy, ok := auth.GetStrategy("wechat")
	if !ok {
		return false
	}
	wechat, ok := strategy.(*processor.WechatAuthStrategy)
	if !ok {
		return false
	}
	wechat.TrackingIdentityClaim = claim
	return true
}
