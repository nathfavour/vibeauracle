package brain

import (
	"testing"

	"github.com/nathfavour/vibeauracle/sys"
)

func TestProviderKeyAcceptsKylrixEnvName(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("OPENROUTER_API", "kylrix-key")
	b := &Brain{config: &sys.Config{}}
	if got := b.providerKey("openrouter"); got != "kylrix-key" {
		t.Fatalf("providerKey(openrouter) = %q", got)
	}
}
