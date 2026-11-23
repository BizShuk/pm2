// Package example embeds PM2's shipped configuration templates and registers
// them with gosdk so `pm2 config default` can seed or reset ~/.config/pm2/.
package example

import (
	_ "embed"

	cfgcmd "github.com/bizshuk/gosdk/v2/cmd/config"
)

//go:embed settings.example.json
var Settings []byte

//go:embed .env.example
var Env []byte

func init() {
	cfgcmd.MustRegisterDefault("settings.json", Settings)
	cfgcmd.MustRegisterDefault(".env", Env)
}
