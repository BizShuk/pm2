package wizard

import (
	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/workflow"
)

// Ecosystem is the whole document the wizard authors: every task of one
// ecosystem file's `apps:` list, sorted by kind — script tasks and tasks
// with subtasks.
//
// It exists so the wizard's collect -> merge -> render -> write pipeline
// carries one value instead of a widening parameter list, and so the
// key-uniqueness check sees both kinds at once.
type Ecosystem struct {
	Apps      []process.AppConfig
	Workflows []workflow.Config
}
