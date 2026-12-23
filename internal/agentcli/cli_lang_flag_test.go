package agentcli

import (
	"testing"

	"vernier/internal/agentcli/deskclient"
)

func TestExtractLangFlagParityWithLeadingScanner(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "separate remote-project value before lang",
			args: []string{"--remote-project", "demo", "--lang", "fr", "plan", "--help"},
			want: "fr",
		},
		{
			name: "single-dash remote-project value before lang",
			args: []string{"-remote-project", "demo", "-lang", "fr", "plan"},
			want: "fr",
		},
		{
			name: "inline remote-project value before lang",
			args: []string{"--remote-project=demo", "--lang=fr", "plan"},
			want: "fr",
		},
		{
			name: "separate remote-profile value before lang",
			args: []string{"--remote-profile", "prod", "--lang", "es", "brief"},
			want: "es",
		},
		{
			name: "inline remote-profile value before lang",
			args: []string{"-remote-profile=prod", "-lang=ko", "brief"},
			want: "ko",
		},
		{
			name: "separate port value before lang",
			args: []string{"--port", "8791", "--lang", "de", "plan"},
			want: "de",
		},
		{
			name: "separate server value before lang",
			args: []string{"--server", "https://desk.example.com", "--lang", "ja", "plan"},
			want: "ja",
		},
		{
			name: "multiple global value flags and bool flag before lang",
			args: []string{
				"--pretty",
				"--port", "8791",
				"--server", "https://desk.example.com",
				"--remote-project", "demo",
				"--remote-profile", "staging",
				"--token", "tok",
				"--ca-cert", "/tmp/ca.pem",
				"--lang", "pt-BR",
				"brief",
			},
			want: "pt-BR",
		},
		{
			name: "global flag value mimicking lang flag is skipped",
			args: []string{"--remote-project", "--lang=ja", "--lang", "fr", "plan"},
			want: "fr",
		},
		{
			name: "repeated leading lang uses last value",
			args: []string{"--lang", "en", "--remote-project", "demo", "--lang=fr", "plan"},
			want: "fr",
		},
		{
			name: "stops at subcommand token",
			args: []string{"plan", "--lang", "fr"},
			want: "",
		},
		{
			name: "keeps leading lang and ignores lang after subcommand",
			args: []string{"--remote-project", "demo", "--lang", "fr", "plan", "--lang", "de"},
			want: "fr",
		},
		{
			name: "stops at double-dash terminator",
			args: []string{"--", "--lang", "fr"},
			want: "",
		},
		{
			name: "keeps leading lang before double-dash terminator",
			args: []string{"--port", "8791", "--lang", "fr", "--", "--lang", "de"},
			want: "fr",
		},
		{
			name: "trailing lang without value clears previous lang",
			args: []string{"--lang", "fr", "--lang"},
			want: "",
		},
		{
			name: "trailing global value flag without value does not panic",
			args: []string{"--lang", "fr", "--remote-project"},
			want: "fr",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := deskclient.ExtractLangFlag(tc.args); got != tc.want {
				t.Fatalf("deskclient.ExtractLangFlag(%v) = %q, want %q", tc.args, got, tc.want)
			}
			if got := ExtractLangFlag(tc.args); got != tc.want {
				t.Fatalf("agentcli.ExtractLangFlag(%v) = %q, want %q", tc.args, got, tc.want)
			}
			if got := ExtractLeadingLangFlag(tc.args); got != tc.want {
				t.Fatalf("agentcli.ExtractLeadingLangFlag(%v) = %q, want %q", tc.args, got, tc.want)
			}
		})
	}
}
