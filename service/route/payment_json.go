package route

import (
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"

	"service/model"
)

// A signature covers a single unambiguous JSON object. Keep Gin's binding
// validation, including required fields, and its support for legacy field case.
func bindPaymentJSON(c *gin.Context, dst any) error {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	if err != nil {
		return model.ErrInvalidIntentObject
	}
	fields, err := model.DecodeIntentObject(body)
	if err != nil {
		return err
	}
	names := make(map[string]struct{}, len(fields))
	for key := range fields {
		// encoding/json matches ASCII names case-insensitively, including
		// Unicode equivalents of S and K. Two spellings must not disagree.
		folded := strings.ToLower(strings.ToUpper(key))
		if _, exists := names[folded]; exists {
			return model.ErrInvalidIntentObject
		}
		names[folded] = struct{}{}
	}
	return binding.JSON.BindBody(body, dst)
}
