package remote

import (
	"encoding/json"
	"fmt"
	"text/tabwriter"

	cliruntime "github.com/bizshuk/pm2/cmd/runtime"
	"github.com/bizshuk/pm2/model"
	"github.com/spf13/cobra"
)

// ListCmd is `pm2 remote list`.
var ListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls"},
	Short:   "List configured remote PM2 daemons and their connection state",
	Args:    cobra.NoArgs,
	RunE:    runList,
}

func runList(cmd *cobra.Command, _ []string) error {
	resp, err := model.SendRequest(cliruntime.SocketPath(), model.Request{
		Command: model.CmdRemoteList,
	})
	if err != nil {
		return fmt.Errorf("daemon is not running; start it with: pm2 daemon start")
	}
	if !resp.OK {
		return fmt.Errorf("daemon: %s", resp.Error)
	}

	var remotes []model.RemoteHostInfo
	if err := json.Unmarshal(resp.Payload, &remotes); err != nil {
		return fmt.Errorf("decode remote list: %w", err)
	}

	out := cmd.OutOrStdout()
	if len(remotes) == 0 {
		fmt.Fprintln(out, "No remote hosts connected. Connect one with: pm2 remote connect <host[:port]>")
		return nil
	}

	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tHOSTNAME\tADDRESS\tSTATUS\tERROR")
	for _, r := range remotes {
		status := "offline"
		if r.Connected {
			status = "connected"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.Name, r.Hostname, r.Addr, status, r.LastError)
	}
	return tw.Flush()
}
