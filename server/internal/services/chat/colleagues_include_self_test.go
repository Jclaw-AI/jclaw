package chat

import "testing"

func TestColleaguesIncludeSelfFlag(t *testing.T) {
	for _, on := range []string{"1", "true", "yes", "on", "TRUE"} {
		if !colleaguesIncludeSelf(on) {
			t.Fatalf("%q 应视为开启", on)
		}
	}

	for _, off := range []string{"", "0", "false", "no", "随便"} {
		if colleaguesIncludeSelf(off) {
			t.Fatalf("%q 不该开启(默认必须保持排除自己)", off)
		}
	}
}

func TestColleagueListedInactiveOptIn(t *testing.T) {
	gone := ContactRecord{Username: "han", Active: false}
	here := ContactRecord{Username: "kimura", Active: true}
	if colleagueListed(gone, "zck-zr", false, false) {
		t.Fatal("默认不能列出停用的人")
	}
	if !colleagueListed(gone, "zck-zr", false, true) {
		t.Fatal("include_inactive=1 要列出停用的人")
	}
	if !colleagueListed(here, "zck-zr", false, false) {
		t.Fatal("在职的人默认要列出")
	}
	if colleagueListed(ContactRecord{Username: "zck-zr", Active: true}, "zck-zr", false, true) {
		t.Fatal("include_inactive 不能顺带把自己放进来")
	}
}
