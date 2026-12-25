package app

import (
	"testing"
)

func TestActorRights(t *testing.T) {
	t.Parallel()

	user, err := NewActor(2, false)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := NewActor(1, true)
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		actor                       Actor
		none, own, foreign, isAdmin bool
	}{
		"nobody":              {Actor{}, false, false, false, false},
		"user":                {user, false, true, false, false},
		"administrator":       {admin, true, true, true, true},
		"local administrator": {LocalAdmin(), true, true, true, true},
	} {
		wantEqual(t, name+": objects of the server", test.actor.MayManage(0), test.none)
		wantEqual(t, name+": own objects", test.actor.MayManage(2), test.own)
		wantEqual(t, name+": foreign objects", test.actor.MayManage(3), test.foreign)
		wantEqual(t, name+": administrator", test.actor.Admin(), test.isAdmin)
	}
	wantErr(t, "nobody", (Actor{}).check(), ErrNoActor)
	wantErr(t, "user", user.checkAdmin(), ErrAdminOnly)
	wantErr(t, "an administrator nobody made", (Actor{admin: true}).checkAdmin(), ErrNoActor)
	if !LocalAdmin().Local() || admin.Local() || (Actor{}).Local() {
		t.Error("only the local administrator is local")
	}
	for _, id := range []int64{0, -1} {
		if _, err := NewActor(id, true); err == nil {
			t.Errorf("user %d is accepted", id)
		}
	}
}

func TestCleanText(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]string{
		"  plain   title ": "plain title", "a\x00b\nc\td": "a b c d", "\u202eevil\u202c\u2066x\u200b\ufeff": "evilx",
		"\u061cعربي": "عربي", "日本語": "日本語", "bad\xffbyte": "bad\ufffdbyte", "a\u2028b\u0085c": "a b c",
	} {
		if got := CleanText(text, 100); got != want {
			t.Errorf("CleanText(%q) = %q, want %q", text, got, want)
		}
	}
	if got := CleanText("őőő", 2); got != "őő" {
		t.Errorf("cut = %q", got)
	}
}
