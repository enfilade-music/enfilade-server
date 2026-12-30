package logging_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/enfilade-music/enfilade-server/internal/infra/logging"
)

func TestRedactsSensitiveFields(t *testing.T) {
	var buf bytes.Buffer
	l := logging.New(&buf, "info", "json")
	l.Info("test event",
		"authorization", "Bearer super-secret-token",
		"password", "hunter2",
		"safe", "visible",
	)
	out := buf.String()
	if strings.Contains(out, "super-secret-token") || strings.Contains(out, "hunter2") {
		t.Fatalf("secret leaked in log output: %s", out)
	}
	if !strings.Contains(out, "[REDACTED]") || !strings.Contains(out, "visible") {
		t.Fatalf("expected redaction placeholder and safe value: %s", out)
	}
}
