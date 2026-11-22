package remote

import (
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"

	cliruntime "github.com/bizshuk/pm2/cmd/runtime"
	daemonremote "github.com/bizshuk/pm2/daemon/remote"
	"github.com/bizshuk/pm2/model"
	"github.com/spf13/cobra"
)

var (
	connectPort      int
	connectName      string
	connectAPIKeyEnv string
)

// ConnectCmd is `pm2 remote connect <host[:port]> [--port 8505] [--name <alias>]`.
var ConnectCmd = &cobra.Command{
	Use:   "connect <host[:port]>",
	Short: "Connect the local daemon to a remote PM2 daemon",
	Example: `  pm2 remote connect liva.local
  pm2 remote connect liva.local --port 8505 --name liva
  pm2 remote connect 192.168.1.10:8505 --api-key-env PM2_API_KEY_LIVA`,
	Args: cobra.ExactArgs(1),
	RunE: runConnect,
}

func init() {
	ConnectCmd.Flags().IntVarP(&connectPort, "port", "p", 0, fmt.Sprintf("Remote daemon TCP port (default %d)", daemonremote.DefaultPort))
	ConnectCmd.Flags().StringVarP(&connectName, "name", "n", "", "Optional alias for this host (defaults to remote OS hostname)")
	ConnectCmd.Flags().StringVar(&connectAPIKeyEnv, "api-key-env", "", "Optional env var name in ~/.config/pm2/.env stored as api_key in settings.json")
}

func runConnect(cmd *cobra.Command, args []string) error {
	host, port := splitHostPort(args[0], connectPort)
	payload, err := json.Marshal(model.RemoteConnectReq{
		Host:   host,
		Port:   port,
		Name:   strings.TrimSpace(connectName),
		APIKey: strings.TrimSpace(connectAPIKeyEnv),
	})
	if err != nil {
		return err
	}

	client := cliruntime.NewCLIClient(cliruntime.SocketPath())
	resp, err := client.Send(model.Request{
		Command: model.CmdRemoteConnect,
		Payload: payload,
	})
	if err != nil {
		return err
	}
	if resp == nil || !resp.OK {
		msg := "no response"
		if resp != nil {
			msg = resp.Error
		}
		return fmt.Errorf("connect remote failed: %s", msg)
	}

	var info model.RemoteHostInfo
	if err := json.Unmarshal(resp.Payload, &info); err != nil {
		return fmt.Errorf("decode remote info: %w", err)
	}

	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Connected to %s (%s) at %s\n", info.Name, info.Hostname, info.Addr)
	fmt.Fprintf(out, "  CLI:  pm2 -H %s list\n", info.Name)
	return nil
}

func splitHostPort(raw string, flagPort int) (string, int) {
	raw = strings.TrimSpace(raw)
	host := raw
	port := flagPort
	if h, p, err := net.SplitHostPort(raw); err == nil {
		host = h
		if port <= 0 {
			if parsed, convErr := strconv.Atoi(p); convErr == nil && parsed > 0 {
				port = parsed
			}
		}
	}
	if port <= 0 {
		port = daemonremote.DefaultPort
	}
	return host, port
}
