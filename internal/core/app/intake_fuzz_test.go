package app

import "testing"

func FuzzParseLinkFile(f *testing.F) {
	f.Add([]byte("\ufeffhttps://youtu.be/aaaaaaaaaaa\r\n# comment\n@handle vimeo.com/1\nnot a link"))
	f.Add([]byte("https://\x00\nHTTP://user:pass@host/\n\u202e://x\n."))
	f.Fuzz(func(t *testing.T, data []byte) {
		list := ParseLinkFile(data)
		if len(list.Links) > MaxLinks || len(list.Refused) > MaxListedLinks || len(list.Refused) > list.RefusedCount {
			t.Fatalf("unbounded list: %d links, %d of %d refusals", len(list.Links), len(list.Refused), list.RefusedCount)
		}
		seen := map[string]bool{}
		for _, target := range list.Links {
			if target.Canonical == "" || seen[target.Canonical] {
				t.Fatalf("empty or repeated link %q", target.Canonical)
			}
			seen[target.Canonical] = true
		}
	})
}
