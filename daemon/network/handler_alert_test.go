package network

import (
	"encoding/json"
	"testing"

	"github.com/bizshuk/pm2/alert"
	"github.com/bizshuk/pm2/model"
)

type alertManager struct {
	pingManager
	got []alert.Alert
}

func (m *alertManager) RaiseAlert(a alert.Alert) error {
	m.got = append(m.got, a)
	return nil
}

// TestAlertCommandMatchesClient: package alert writes its own request
// (it may not import model), so the two spellings of the command must
// agree.
func TestAlertCommandMatchesClient(t *testing.T) {
	if string(model.CmdAlert) != alert.Command {
		t.Fatalf("model.CmdAlert %q != alert.Command %q", model.CmdAlert, alert.Command)
	}
}

func TestDispatchAlert(t *testing.T) {
	m := &alertManager{}
	payload, _ := json.Marshal(alert.Alert{Task: "ns:t", Message: "hi"})
	resp := dispatch(model.Request{Command: model.CmdAlert, Payload: payload}, m)
	if !resp.OK || len(m.got) != 1 || m.got[0].Task != "ns:t" {
		t.Fatalf("resp %+v, got %+v", resp, m.got)
	}

	if resp := dispatch(model.Request{Command: model.CmdAlert, Payload: payload}, pingManager{}); resp.OK {
		t.Error("a Manager that is not an Alerter must refuse")
	}
}
