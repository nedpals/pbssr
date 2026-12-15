package pocketbase

import (
	"net/http"

	"github.com/pocketbase/pocketbase/core"
)

// The default adapter logger records the severity in production. Explicit
// application loggers can still inspect trusted arguments.
func defaultJSLogger(app core.App, message string) func(string, ...any) {
	return func(level string, args ...any) {
		logger := app.Logger()
		var log func(string, ...any)
		switch level {
		case "error":
			log = logger.Error
		case "warn":
			log = logger.Warn
		default:
			return
		}
		if app.IsDev() {
			log(message, "args", args)
		} else {
			log(message)
		}
	}
}

// PocketBase records API error causes as request log details. Pass raw SSR
// errors to that logger only when the operator enabled development mode.
func renderErrorDetails(app core.App, err error) error {
	if app != nil && app.IsDev() {
		return err
	}
	return nil
}

func renderErrorAttrs(app core.App, req *http.Request, err error) []any {
	if renderErrorDetails(app, err) == nil {
		return nil
	}
	path := ""
	if req != nil && req.URL != nil {
		path = req.URL.Path
	}
	return []any{"path", path, "error", err}
}
