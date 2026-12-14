package process

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// Task names follow `<Project> <Purpose> - <Frequency>`. Project is the
// first Capital Case word, Purpose is the remaining Capital Case words
// (at least one), and Frequency is one of TaskFrequencies or a period
// like `5h` or `10m`. Example: `Pm2 Classify Photo - Daily`.

const (
	FREQUENCY_HOURLY    = "Hourly"
	FREQUENCY_DAILY     = "Daily"
	FREQUENCY_WEEKLY    = "Weekly"
	FREQUENCY_MONTHLY   = "Monthly"
	FREQUENCY_ALWAYS    = "Always"
	FREQUENCY_ON_DEMAND = "On Demand"
)

// TaskFrequencies lists the accepted Frequency suffixes.
var TaskFrequencies = []string{
	FREQUENCY_HOURLY, FREQUENCY_DAILY, FREQUENCY_WEEKLY,
	FREQUENCY_MONTHLY, FREQUENCY_ALWAYS, FREQUENCY_ON_DEMAND,
}

var taskNamePattern = regexp.MustCompile(
	`^[A-Z0-9]\S*( [A-Z0-9]\S*)+ - (` + strings.Join(TaskFrequencies, "|") + `|[1-9][0-9]*[smhdw])$`,
)

// ValidateTaskName rejects a name outside `<Project> <Purpose> - <Frequency>`.
func ValidateTaskName(name string) error {
	if strings.Contains(name, "/") {
		return fmt.Errorf("task name %q must not contain %q, which separates a subtask from its task", name, "/")
	}
	if taskNamePattern.MatchString(name) {
		return nil
	}
	return fmt.Errorf(
		"task name %q must be `<Project> <Purpose> - <Frequency>` "+
			"(Project and Purpose in Capital Case, at least one word each, Frequency one of %s, or a period like `5h`, `10m`), e.g. `Pm2 Classify Photo - Daily`",
		name, strings.Join(TaskFrequencies, ", "),
	)
}

// FormatTaskName builds a valid name from a project, a purpose, and the
// app's schedule.
func FormatTaskName(project, purpose string, app AppConfig) string {
	return fmt.Sprintf("%s %s - %s", capitalWords(project), capitalWords(purpose), TaskFrequency(app))
}

// TaskFrequency derives the Frequency term from the app's schedule:
// a cron task by its fields, an optional task On Demand, otherwise Always.
func TaskFrequency(app AppConfig) string {
	fields := strings.Fields(app.Cron)
	switch {
	case len(fields) != 5:
		if app.Optional {
			return FREQUENCY_ON_DEMAND
		}
		return FREQUENCY_ALWAYS
	case !isFixed(fields[1]):
		return FREQUENCY_HOURLY
	case fields[2] != "*":
		return FREQUENCY_MONTHLY
	case fields[4] != "*":
		return FREQUENCY_WEEKLY
	default:
		return FREQUENCY_DAILY
	}
}

func isFixed(field string) bool {
	return strings.IndexFunc(field, func(r rune) bool { return !unicode.IsDigit(r) }) < 0
}

func capitalWords(s string) string {
	words := strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == '-' || r == '_' })
	for i, w := range words {
		r := []rune(w)
		r[0] = unicode.ToUpper(r[0])
		words[i] = string(r)
	}
	if len(words) == 0 {
		return "Task"
	}
	return strings.Join(words, " ")
}

// TEST_NAMESPACE_PREFIX marks a namespace that belongs to test code, e.g.
// `Test_CI`; the rest of the name still follows Capital Case.
const TEST_NAMESPACE_PREFIX = "Test_"

// namespacePattern is Capital Case: one or more words, each starting
// upper-case (or with a digit), with no `:` or `/` that would break a key.
// Test code may prefix it with TEST_NAMESPACE_PREFIX.
var namespacePattern = regexp.MustCompile(`^(` + TEST_NAMESPACE_PREFIX + `)?[A-Z0-9][A-Za-z0-9]*( [A-Z0-9][A-Za-z0-9]*)*$`)

// ValidateNamespace rejects a namespace outside Capital Case, e.g. `Infra`,
// `CI`, or a test namespace such as `Test_CI`.
func ValidateNamespace(namespace string) error {
	if namespacePattern.MatchString(namespace) {
		return nil
	}
	return fmt.Errorf("namespace %q must be Capital Case (each word starts upper-case, letters and digits only), optionally prefixed %q for tests, e.g. `Infra`, `Test_CI`", namespace, TEST_NAMESPACE_PREFIX)
}
