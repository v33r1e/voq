package core

// PushAudioInput injects raw 16kHz S16LE PCM audio recorded from microphone.
func (e *Engine) PushAudioInput(pcm []byte) {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c != nil {
		if c.ActiveCall != nil && c.ActiveCall.Running {
			c.ActiveCall.PushMicrophonePCM(pcm)
		} else if c.SecretGroups != nil {
			sess := c.SecretGroups.GetActiveVoice()
			if sess != nil && sess.IsConnected {
				sess.PushMicrophonePCM(pcm)
			}
		}
	}
}

// PollAudioOutput returns decrypted 16kHz S16LE PCM audio ready to be played.
func (e *Engine) PollAudioOutput() []byte {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c != nil && c.ActiveCall != nil && c.ActiveCall.Running {
		return c.ActiveCall.PopPlaybackPCM(1280) // 40ms @ 16kHz S16LE mono
	}
	if c != nil && c.SecretGroups != nil {
		sess := c.SecretGroups.GetActiveVoice()
		if sess != nil && sess.IsConnected {
			return sess.PopPlaybackPCM(1280)
		}
	}
	return nil
}
