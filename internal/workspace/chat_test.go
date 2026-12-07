package workspace

import "testing"

func TestChatName(t *testing.T) {
	for in, want := range map[string]string{
		"":                     "chat",
		"   ?! ":               "chat",
		"Como faço X?":         "como-faco-x",
		"fix the login.go bug": "fix-the-login-go-bug",
		"explain why the cache invalidation fails": "explain-why-the-cache",
		"Como faço pra rodar os testes?":           "como-faco-pra-rodar-os",
		"supercalifragilisticexpialidocious":       "supercalifragilisticexpi",
	} {
		if got := ChatName(in); got != want {
			t.Errorf("ChatName(%q) = %q, want %q", in, got, want)
		}
	}
}
