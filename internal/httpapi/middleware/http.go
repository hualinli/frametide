package middleware

import "github.com/cloudwego/hertz/pkg/app"

// Logs and metric labels share the route template, never the raw URL.
func requestMeta(c *app.RequestContext) (method, route string) {
	route = c.FullPath()
	if route == "" {
		route = "unmatched"
	}
	method = string(c.Method())
	switch method {
	case "GET", "HEAD", "POST", "PATCH", "PUT", "OPTIONS", "DELETE":
	default:
		method = "OTHER"
	}
	return method, route
}
