//go:build !cgo || android

package secretgroups

func (m *Manager) StartDesktopVoiceHardware() error {
	return nil
}

func (m *Manager) StopDesktopVoiceHardware() {
}
