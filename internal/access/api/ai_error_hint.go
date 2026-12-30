package api

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/gin-gonic/gin"
)

// errorHintHeader carries actionable remediation guidance on HTTP 400 responses
// without altering frozen legacy JSON response envelopes or message strings.
const errorHintHeader = "X-WK-Error-Hint"

func setErrorHint(c *gin.Context, hint string) {
	if c == nil || hint == "" {
		return
	}
	c.Header(errorHintHeader, hint)
}

// describeJSONBindHint returns an actionable X-WK-Error-Hint value for JSON
// syntax or field-type decode errors while leaving legacy JSON bodies untouched.
func describeJSONBindHint(err error, extraGuidance string) string {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) && typeErr.Field != "" {
		if typeErr.Field == "payload" && typeErr.Type.String() == "string" {
			return fmt.Sprintf(
				"field %q expects a Base64-encoded string, got JSON %s; encode message payload bytes as standard Base64 on POST /message/send",
				typeErr.Field,
				typeErr.Value,
			)
		}
		hint := fmt.Sprintf(
			"field %q expects %s, got %s; see https://docs.githubim.com/contracts/product-http.openapi.json",
			typeErr.Field,
			typeErr.Type.String(),
			typeErr.Value,
		)
		if extraGuidance != "" {
			hint += " (" + extraGuidance + ")"
		}
		return hint
	}
	hint := "request body must be valid JSON; see https://docs.githubim.com/contracts/product-http.openapi.json"
	if extraGuidance != "" {
		hint += " (" + extraGuidance + ")"
	}
	return hint
}
