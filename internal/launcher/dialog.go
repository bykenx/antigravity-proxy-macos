package launcher

import (
	"context"
	"fmt"
	"strings"
)

// Dialogs shows native dialogs through osascript. It intentionally does not
// require any GUI framework or accessibility permissions.
type Dialogs interface {
	Alert(ctx context.Context, title, message string) error
	Confirm(ctx context.Context, title, message, continueLabel string) (bool, error)
}

// OSADialogs implements Dialogs with /usr/bin/osascript.
type OSADialogs struct {
	Runner Runner
}

// Alert shows a single-button dialog.
func (d OSADialogs) Alert(ctx context.Context, title, message string) error {
	script := fmt.Sprintf(`display dialog "%s" with title "%s" buttons {"OK"} default button "OK"`,
		escapeAppleScript(message), escapeAppleScript(title))
	_, stderr, err := d.Runner.Run(ctx, "/usr/bin/osascript", "-e", script)
	if err != nil {
		return fmt.Errorf("osascript: %w (%s)", err, strings.TrimSpace(stderr))
	}
	return nil
}

// Confirm shows a two-button dialog and reports whether the user continued.
func (d OSADialogs) Confirm(ctx context.Context, title, message, continueLabel string) (bool, error) {
	if continueLabel == "" {
		continueLabel = "Continue"
	}
	script := fmt.Sprintf(`display dialog "%s" with title "%s" buttons {"Cancel", "%s"} default button "%s" with icon caution`,
		escapeAppleScript(message), escapeAppleScript(title), escapeAppleScript(continueLabel), escapeAppleScript(continueLabel))
	stdout, stderr, err := d.Runner.Run(ctx, "/usr/bin/osascript", "-e", script)
	if err != nil {
		return false, fmt.Errorf("osascript: %w (%s)", err, strings.TrimSpace(stderr))
	}
	return strings.Contains(stdout, "button returned:"+continueLabel), nil
}

func escapeAppleScript(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "\r\n", `\n`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return s
}
