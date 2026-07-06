package middleware

import (
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
)

type HPPOptions struct {
	CheckBody        bool
	CheckQuery       bool
	CheckContentType string
	Whitelist        []string
}

func (opts HPPOptions) Hpp() gin.HandlerFunc {
	return func(c *gin.Context) {
		method := c.Request.Method
		if opts.CheckBody && (method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch || method == http.MethodDelete) && isCorrectContentType(c, opts.CheckContentType) {
			// filter body parameters
			filterParameters(c, opts.Whitelist)
		}
		if opts.CheckQuery && c.Request.URL.Query() != nil {
			// filter query parameters
			filterQueryParameters(c)
		}
		c.Next()
	}
}

func isCorrectContentType(c *gin.Context, contentType string) bool {
	return strings.Contains(c.Request.Header.Get("Content-Type"), contentType)
}

func filterParameters(c *gin.Context, whitelist []string) {
	err := c.Request.ParseForm()
	if err != nil {
		log.Printf("Error parsing form: %v", err)
		return
	}

	for key, values := range c.Request.PostForm {
		if len(values) > 1 {
			c.Request.PostForm.Set(key, values[0])
		}
		if !slices.Contains(whitelist, key) {
			c.Request.PostForm[key] = []string{values[0]}
		}
	}
}

// filterQueryParameters collapses any query parameter repeated multiple
// times down to its first value, mitigating HTTP Parameter Pollution. It
// does not remove parameters outright - restricting which query keys an
// endpoint accepts is that handler's responsibility, not this generic
// middleware's; deleting unlisted keys here would silently break any
// endpoint's filters that aren't on a fixed, global whitelist.
func filterQueryParameters(c *gin.Context) {
	query := c.Request.URL.Query()
	changed := false
	for key, values := range query {
		if len(values) > 1 {
			query.Set(key, values[0])
			changed = true
		}
	}
	if changed {
		c.Request.URL.RawQuery = query.Encode()
	}
}
