package remote

import (
	"encoding/json"
	"fmt"

	cliruntime "github.com/bizshuk/pm2/cmd/runtime"
	"github.com/bizshuk/pm2/model"
	"github.com/spf13/cobra"
)

// DisconnectCmd is `pm2 remote disconnect <name>`.
var DisconnectCmd = &cobra.Command{
	Use:     "disconnect <name>",
	Aliases: []string{"rm", "remove"},
	Short:   "Disconnect and remove a remote PM2 daemon",
	Args:    cobra.ExactArgs(1),
	RunE:    runDisconnect,
}

func runDisconnect(cmd *cobra.Command, args []string) error {
	name := args[0]
	payload, err := json.Marshal(model.RemoteDisconnectReq{Name: name})
	if err != nil {
		return err
	}
	client := cliruntime.NewCLIClient(cliruntime.SocketPath())
	if err := client.SendOK(model.Request{
		Command: model.CmdRemoteDisconnect,
		Payload: payload,
	}); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Disconnected remote host %s\n", name)
	return nil
}
