package rtc

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/pion/logging"
)

// pionLogs routes Pion's logging to the server's logger. Pion reports routine network noise
// (unreachable candidates, sockets closed at shutdown) as warnings and errors, so its errors
// become warnings and everything else debug output.
type pionLogs struct{ log *slog.Logger }

func (f pionLogs) NewLogger(scope string) logging.LeveledLogger {
	return pionLogger{f.log.With("component", "pion-"+scope)}
}

type pionLogger struct{ log *slog.Logger }

func (l pionLogger) emit(level slog.Level, msg string) { l.log.Log(context.Background(), level, msg) }

func (l pionLogger) Trace(string)          {}
func (l pionLogger) Tracef(string, ...any) {}
func (l pionLogger) Debug(msg string)      { l.emit(slog.LevelDebug, msg) }
func (l pionLogger) Debugf(format string, a ...any) {
	l.emit(slog.LevelDebug, fmt.Sprintf(format, a...))
}
func (l pionLogger) Info(msg string) { l.emit(slog.LevelDebug, msg) }
func (l pionLogger) Infof(format string, a ...any) {
	l.emit(slog.LevelDebug, fmt.Sprintf(format, a...))
}
func (l pionLogger) Warn(msg string) { l.emit(slog.LevelDebug, msg) }
func (l pionLogger) Warnf(format string, a ...any) {
	l.emit(slog.LevelDebug, fmt.Sprintf(format, a...))
}
func (l pionLogger) Error(msg string) { l.emit(slog.LevelWarn, msg) }
func (l pionLogger) Errorf(format string, a ...any) {
	l.emit(slog.LevelWarn, fmt.Sprintf(format, a...))
}
