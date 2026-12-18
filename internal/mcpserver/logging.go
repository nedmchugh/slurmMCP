// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package mcpserver

import (
	"context"
	"log/slog"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// loggingMiddleware logs every tool call and resource read: at debug level
// when it succeeds, at warn level when it fails, with the duration. Tool
// arguments are not logged here (a submitted script could be large or
// sensitive); the Slurm client logs the commands it runs.
func loggingMiddleware(logger *slog.Logger) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			var attrs []any
			switch p := req.GetParams().(type) {
			case *mcp.CallToolParamsRaw:
				attrs = append(attrs, "tool", p.Name)
			case *mcp.ReadResourceParams:
				attrs = append(attrs, "uri", p.URI)
			default:
				return next(ctx, method, req)
			}
			start := time.Now()
			res, err := next(ctx, method, req)
			attrs = append(attrs, "method", method, "duration", time.Since(start).Round(time.Millisecond))
			if err != nil {
				logger.Warn("request failed", append(attrs, "error", err)...)
			} else if r, ok := res.(*mcp.CallToolResult); ok && r.IsError {
				logger.Warn("tool returned an error", append(attrs, "error", toolErrorText(r))...)
			} else {
				logger.Debug("request handled", attrs...)
			}
			return res, err
		}
	}
}

func toolErrorText(r *mcp.CallToolResult) string {
	for _, c := range r.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			return t.Text
		}
	}
	return ""
}
