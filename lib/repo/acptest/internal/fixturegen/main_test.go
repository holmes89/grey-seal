package main

import "testing"

func TestScrub(t *testing.T) {
	cases := map[string]string{
		`{"cwd":"/tmp/claude-1000/s/075377715059/scratchpad/acp-spike-2057518835/wt/math.go"}`: `{"cwd":"/work/checkout/math.go"}`,
		`{"command":"/home/someone/projects/wip/grey-seal/acp-spike/spike/acp/bin/mcpstub"}`:   `{"command":"/host/spike/acp/bin/mcpstub"}`,
		`{"p":"/home/someone/.config/opencode"}`:                                               `{"p":"/host/.config/opencode"}`,
		`{"p":"/tmp/other/file"}`:                                                              `{"p":"/host/tmpdir/file"}`,
		`{"k":"sk-abcdefghijklmnop1234"}`:                                                      `{"k":"<redacted>"}`,
		`{"h":"Authorization: Bearer abcdefghijklmnopqrstuv"}`:                                 `{"h":"Authorization: <redacted>"}`,
		`{"t":"ghp_abcdefghijklmnopqrstuvwxyz0123"}`:                                           `{"t":"<redacted>"}`,
	}
	for in, want := range cases {
		if got := Scrub(in); got != want {
			t.Errorf("Scrub(%s) = %s, want %s", in, got, want)
		}
		if leftoverRe.MatchString(Scrub(in)) {
			t.Errorf("Scrub(%s) left a host path", in)
		}
	}
}
