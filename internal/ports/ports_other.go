//go:build !linux && !darwin

package ports

// Listening has no source on this platform.
func Listening() []Listener { return nil }
