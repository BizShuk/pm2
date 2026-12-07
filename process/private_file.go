package process

import "os"

// WritePrivateFile writes data to path readable by its owner only. The
// dump files hold each task's declared `env`, which may carry a secret.
// WriteFile's mode applies only to a file it creates, so an existing one
// is tightened before the data goes in.
func WritePrivateFile(path string, data []byte) error {
	if err := os.Chmod(path, 0o600); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
