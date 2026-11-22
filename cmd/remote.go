package cmd

import (
	remotecmd "github.com/bizshuk/pm2/cmd/remote"
	"github.com/spf13/cobra"
)

// RemoteCmd is the `pm2 remote` command namespace for managing persistent
// socket connections to remote PM2 daemons.
var RemoteCmd = &cobra.Command{
	Use:   "remote",
	Short: "Connect to and manage remote PM2 daemons",
	Long: "Manage persistent socket connections from the local PM2 daemon to\n" +
		"remote PM2 daemons configured under `servers` in settings.json. Once\n" +
		"connected, target any remote host with `-H <hostname>` or switch to it\n" +
		"in the web dashboard.",
}

func init() {
	RemoteCmd.AddCommand(
		remotecmd.ConnectCmd,
		remotecmd.DisconnectCmd,
		remotecmd.ListCmd,
	)
}
