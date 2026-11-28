package pathspell

import (
	"strings"
	"testing"
)

// A transcript-sized text: 50 MB with a reference every few kilobytes, which
// is roughly what a long working session in a workspace looks like.
func bigTranscript() string {
	var b strings.Builder
	line := `{"type":"user","cwd":"C:\\Users\\me\\OneDrive\\ACME\\BILLING\\REPOS","message":{"content":"` + strings.Repeat("x", 4000) + `"}}` + "\n"
	for b.Len() < 50<<20 {
		b.WriteString(line)
	}
	return b.String()
}

func BenchmarkRewrite50MB(b *testing.B) {
	text := bigTranscript()
	b.SetBytes(int64(len(text)))
	b.ResetTimer()
	for b.Loop() {
		Rewrite(text, oldRoot, newRoot)
	}
}
