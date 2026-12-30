package api

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/gin-gonic/gin"
)

// errorHintHeader carries actionable remediation guidance on HTTP 400 responses
// without altering frozen legacy JSON response envelopes.
const errorHintHeader = "X-WK-Error-Hint"

func setErrorHint(c *gin.Context, hint string) {
	if c == nil || hint == "" {
		return
	}
	c.Header(errorHintHeader, hint)
}

// describeSendBindError preserves exact `"invalid request"` on malformed JSON
// syntax while surfacing field-level diagnostics for JSON type mismatches.
func describeSendBindError(err error) (string, string) {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) && typeErr.Field != "" {
		if typeErr.Field == "payload" {
			return fmt.Sprintf(
					"invalid payload: payload must be a base64-encoded string, not a JSON %s",
					typeErr.Value,
				),
				"encode message payload bytes as a standard Base64 string on POST /message/send"
		}
		return fmt.Sprintf(
				"invalid request: field %q expects %s, got %s",
				typeErr.Field,
				typeErr.Type.String(),
				typeErr.Value,
			),
			fmt.Sprintf(
				"pass a valid %s for %q; see https://docs.githubim.com/contracts/product-http.openapi.json",
				typeErr.Type.String(),
				typeErr.Field,
			)
	}
	return "invalid request", "request body must be valid JSON; see https://docs.githubim.com/contracts/product-http.openapi.json"
}

// describeLegacyBindError preserves exact legacy syntax-error strings (such as
// `"数据格式有误！"` or `"invalid request"`) while explaining JSON field type errors.
func describeLegacyBindError(err error, syntaxFallback string, extraHint string) (string, string) {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) && typeErr.Field != "" {
		msg := fmt.Sprintf(
			"invalid request: field %q expects %s, got %s",
			typeErr.Field,
			typeErr.Type.String(),
			typeErr.Value,
		)
		if extraHint != "" {
			msg = msg + " (" + extraHint + ")"
		}
		hint := fmt.Sprintf("pass a valid %s for %q", typeErr.Type.String(), typeErr.Field)
		if extraHint != "" {
			hint = hint + "; " + extraHint
		}
		return msg, hint
	}
	hint := "request body must be valid JSON; see https://docs.githubim.com/contracts/product-http.openapi.json"
	if extraHint != "" {
		hint = hint + " (" + extraHint + ")"
	}
	return syntaxFallback, hint
}
