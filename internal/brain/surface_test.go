package brain

import "testing"

func TestEnvSurface(t *testing.T) {
	for env, want := range map[string]string{"": "", "cli": SurfaceTerminal, "claude-desktop": SurfaceCodeTab} {
		t.Setenv("CLAUDE_CODE_ENTRYPOINT", env)
		if got := EnvSurface(); got != want {
			t.Errorf("%q: %q, want %q", env, got, want)
		}
	}
}
