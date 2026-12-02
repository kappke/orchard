// Package notify sends best-effort desktop notifications.
package notify

import (
	"context"
	"os/exec"
	"time"
)

// Send uses notify-send when installed, otherwise calls the freedesktop
// notification service over D-Bus with busctl (always present on systemd
// systems). Failures are ignored: notifications must never break a caller.
func Send(title, body string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := exec.LookPath("notify-send"); err == nil {
		_ = exec.CommandContext(ctx, "notify-send", "-a", "orchard", title, body).Run()
		return
	}
	_ = exec.CommandContext(ctx, "busctl", "--user", "call",
		"org.freedesktop.Notifications", "/org/freedesktop/Notifications",
		"org.freedesktop.Notifications", "Notify", "susssasa{sv}i",
		"orchard", "0", "", title, body, "0", "0", "-1").Run()
}
