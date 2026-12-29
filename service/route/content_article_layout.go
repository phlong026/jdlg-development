package route

import (
	"github.com/gin-gonic/gin"
	"service/tracking"
)

const articleLayoutHeader = "X-JDLG-Article-Layout"

func supportsArticleBackgrounds(c *gin.Context) bool {
	return c.GetHeader(articleLayoutHeader) == "backgrounds-v1"
}

// Negotiate the Mini Program representation at the HTTP boundary so
// published snapshots, management tools and H5 retain the canonical layout.
func miniprogramArticleLayoutResponse(c *gin.Context, out any, err error) {
	c.Writer.Header().Add("Vary", articleLayoutHeader)
	if err != nil || supportsArticleBackgrounds(c) {
		trackingResponse(c, out, err)
		return
	}

	switch result := out.(type) {
	case tracking.Content:
		out, err = tracking.ArticleForLegacyClient(result)
	case collectionReaderContent:
		result.Content, err = tracking.ArticleForLegacyClient(result.Content)
		out = result
	case publicProtectedReaderContent:
		result.Content, err = tracking.ArticleForLegacyClient(result.Content)
		out = result
	case tracking.List:
		if contents, ok := result.Items.([]tracking.Content); ok {
			projected := make([]tracking.Content, len(contents))
			for index, content := range contents {
				projected[index], err = tracking.ArticleForLegacyClient(content)
				if err != nil {
					break
				}
			}
			result.Items = projected
			out = result
		}
	case map[string]any:
		content, ok := result["content"].(tracking.Content)
		if !ok {
			// An idempotent publish replay decodes its persisted content as JSON.
			content, ok = publishedContent(result)
		}
		if ok {
			result["content"], err = tracking.ArticleForLegacyClient(content)
		}
	}
	trackingResponse(c, out, err)
}
