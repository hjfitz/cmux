// Package cli implements the cmux subcommands.
package cli

import (
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/hjfitz/cmux/internal/client"
	"github.com/hjfitz/cmux/internal/paths"
	"github.com/hjfitz/cmux/internal/proto"
)

func runtimeDir() (string, error) { return paths.RuntimeDir() }

// New creates a window and attaches to it.
func New(version, name, cwd string, args []string, shell bool) error {
	dir, err := runtimeDir()
	if err != nil {
		return err
	}
	if cwd == "" {
		if cwd, err = os.Getwd(); err != nil {
			return err
		}
	}
	c, err := EnsureDaemon(dir, version)
	if err != nil {
		return err
	}
	var resp proto.NewResp
	if err := c.Request(proto.TNewReq, proto.NewReq{Name: name, Cwd: cwd, Args: args, Shell: shell}, proto.TNewResp, &resp); err != nil {
		c.Close()
		return err
	}
	if resp.Error != "" {
		c.Close()
		return fmt.Errorf("%s", resp.Error)
	}
	return attachTUI(c, resp.ID)
}

// Attach connects to the daemon (booting it if needed) and attaches,
// optionally focused on target. raw skips the composited UI.
func Attach(version, target string, raw bool) error {
	dir, err := runtimeDir()
	if err != nil {
		return err
	}
	c, err := EnsureDaemon(dir, version)
	if err != nil {
		return err
	}
	if raw {
		return attachRaw(c, target)
	}
	return attachTUI(c, target)
}

// Ls prints the instance table. A missing daemon means no instances, not an
// error.
func Ls(version string) error {
	dir, err := runtimeDir()
	if err != nil {
		return err
	}
	c, err := client.Dial(dir, version)
	if err != nil {
		fmt.Println("no cmux daemon running")
		return nil
	}
	defer c.Close()
	var resp proto.ListResp
	if err := c.Request(proto.TListReq, struct{}{}, proto.TListResp, &resp); err != nil {
		return err
	}
	if len(resp.Instances) == 0 {
		fmt.Println("no instances (create one with `cmux new`)")
		return nil
	}
	winName := make(map[string]string, len(resp.Windows))
	for _, win := range resp.Windows {
		name := win.Name
		if win.Title != "" {
			name = win.Title
		}
		winName[win.ID] = name
	}
	w := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "WINDOW\tPANE\tSTATUS\tUPTIME\tPID\tCWD")
	for _, i := range resp.Instances {
		status := displayStatus(i)
		attached := ""
		if i.Attached {
			attached = " (attached)"
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s%s\t%s\t%d\t%s\n", winName[i.WindowID], displayName(i), status, attached, uptime(i.StartedAt), i.Pid, i.Cwd)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if u := resp.Usage; u != nil {
		fmt.Printf("usage: 5h %.0f%% · wk %.0f%%\n", u.FiveHourPct, u.SevenDayPct)
	}
	return nil
}

// displayName prefers claude's own session title when one exists; both it
// and the underlying name resolve as command targets.
func displayName(i proto.InstanceInfo) string {
	if i.Title != "" {
		return i.Title
	}
	return i.Name
}

func displayStatus(i proto.InstanceInfo) string {
	switch i.Status {
	case "exited":
		return "done"
	case "crashed":
		if i.ExitCode != nil {
			return fmt.Sprintf("error(%d)", *i.ExitCode)
		}
		return "error"
	}
	if i.ClaudeStatus != "" {
		if i.ClaudeStatus == "waiting" && i.WaitingFor != "" {
			return fmt.Sprintf("waiting(%s)", i.WaitingFor)
		}
		return i.ClaudeStatus
	}
	return i.Status
}

func uptime(t time.Time) string {
	d := time.Since(t).Round(time.Second)
	switch {
	case d > time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	case d > time.Minute:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
}

// Kill terminates an instance (or removes an exited one from the list).
func Kill(version, target string) error {
	dir, err := runtimeDir()
	if err != nil {
		return err
	}
	c, err := client.Dial(dir, version)
	if err != nil {
		return fmt.Errorf("no cmux daemon running")
	}
	defer c.Close()
	var resp proto.KillResp
	if err := c.Request(proto.TKillReq, proto.KillReq{Target: target}, proto.TKillResp, &resp); err != nil {
		return err
	}
	if resp.Error != "" {
		return fmt.Errorf("%s", resp.Error)
	}
	return nil
}

// Rename changes an instance's name (the new name wins over claude titles).
func Rename(version, target, newName string) error {
	dir, err := runtimeDir()
	if err != nil {
		return err
	}
	c, err := client.Dial(dir, version)
	if err != nil {
		return fmt.Errorf("no cmux daemon running")
	}
	defer c.Close()
	var resp proto.RenameResp
	if err := c.Request(proto.TRenameReq, proto.RenameReq{Target: target, NewName: newName}, proto.TRenameResp, &resp); err != nil {
		return err
	}
	if resp.Error != "" {
		return fmt.Errorf("%s", resp.Error)
	}
	if resp.Name != newName {
		fmt.Printf("renamed to %s (%s was taken)\n", resp.Name, newName)
	}
	return nil
}

// Restore rebuilds the previous daemon's windows (claude sessions resumed
// via --resume) and attaches.
func Restore(version string) error {
	dir, err := runtimeDir()
	if err != nil {
		return err
	}
	c, err := EnsureDaemon(dir, version)
	if err != nil {
		return err
	}
	var resp proto.RestoreResp
	if err := c.Request(proto.TRestoreReq, struct{}{}, proto.TRestoreResp, &resp); err != nil {
		c.Close()
		return err
	}
	if resp.Error != "" {
		c.Close()
		return fmt.Errorf("%s", resp.Error)
	}
	fmt.Printf("restored %d window(s)\n", resp.Restored)
	return attachTUI(c, "")
}

// KillServer stops the daemon (and with it, every instance).
func KillServer(version string) error {
	dir, err := runtimeDir()
	if err != nil {
		return err
	}
	c, err := client.Dial(dir, version)
	if err != nil {
		fmt.Println("no cmux daemon running")
		return nil
	}
	defer c.Close()
	return c.Request(proto.TKillServerReq, struct{}{}, proto.TKillServerResp, nil)
}
