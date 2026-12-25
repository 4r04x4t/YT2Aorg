package childenv

import (
	"strings"
	"testing"
)

func TestEnvironmentAllowsOnlySafeParentValues(t *testing.T) {
	t.Setenv("PATH", "/safe/bin")
	t.Setenv("HOME", "/safe/home")
	t.Setenv("YT2AORG_TELEGRAM_TOKEN", "bot-secret")
	t.Setenv("YT2AORG_SECRET_KEY", "master-secret")
	t.Setenv("IA_ACCESS_KEY_ID", "access-secret")
	t.Setenv("IA_SECRET_ACCESS_KEY", "secret-key")
	t.Setenv("UNRELATED_SECRET", "unrelated")

	environment := Environment([]string{
		"PATH=/explicit/bin",
		"EXPLICIT=value",
		"YT2AORG_TELEGRAM_TOKEN=still-secret",
		"YT2AORG_SECRET_KEY=still-master-secret",
		"malformed",
	})
	joined := strings.Join(environment, "\n")
	for _, secret := range []string{
		"bot-secret", "master-secret", "access-secret", "secret-key", "UNRELATED_SECRET", "still-secret",
	} {
		if strings.Contains(joined, secret) {
			t.Fatalf("environment leaked %q: %s", secret, joined)
		}
	}
	for _, expected := range []string{"PATH=/explicit/bin", "HOME=/safe/home", "EXPLICIT=value"} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("environment lacks %q: %s", expected, joined)
		}
	}
}
