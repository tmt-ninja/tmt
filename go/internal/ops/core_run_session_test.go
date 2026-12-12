package ops

import (
	"strings"
	"testing"
)

const fakeRunSession = `read -r capabilities
printf '{"session":{"terminalCommandOutput":true}}\n'
read -r run
case "$run" in *'"stream":true'*) ;; *) printf '{"error":{"code":"NO_STREAM","message":"stream not asked"}}\n'; exit 0;; esac
printf '{"commandOutput":{"sequence":0,"stream":"stdout","text":"a"}}\n'
printf '{"commandOutput":{"sequence":1,"stream":"stderr","text":"b\\n"}}\n'
printf '{"runId":"r1","stdout":"a","stderr":"b\\n","exitCode":0}\n'
read -r keep
case "$keep" in *'"replyTag":1'*) printf '{"keepReply":{"replyTag":1,"resource":{"terminalId":"t1"}}}\n';; esac
while read -r more; do :; done`

func TestARunStreamsItsOutputAndKeepsTheStagedResult(t *testing.T) {
	core := fakeTMT(t, fakeRunSession)
	never := func() bool { return false }
	session, err := core.runSession(never)
	if err != nil {
		t.Fatal(err)
	}
	defer session.close()
	var pieces []string
	result, err := session.run(Obj("command", "x"), never, func(stderr bool, text string, legacy bool) {
		pieces = append(pieces, map[bool]string{false: "out:", true: "err:"}[stderr]+text)
	})
	if err != nil || strings.Join(pieces, ",") != "out:a,err:b\n" || !Equal(result.Get("runId"), "r1") {
		t.Fatalf("%v %q %+v", err, pieces, result)
	}
	kept, err := session.keep("r1")
	if err != nil || !Equal(kept.Get("terminalId"), "t1") {
		t.Fatalf("%+v %v", kept, err)
	}
}

func TestARunWithABadFrameIsUnconfirmed(t *testing.T) {
	core := fakeTMT(t, `read -r c; printf '{"session":{"terminalCommandOutput":true}}\n'; read -r r; printf '{"commandOutput":{"sequence":5,"stream":"stdout","text":"a"}}\n'; sleep 5`)
	never := func() bool { return false }
	session, err := core.runSession(never)
	if err != nil {
		t.Fatal(err)
	}
	defer session.close()
	if _, err := session.run(Obj("command", "x"), never, func(bool, string, bool) {}); err == nil || err.Message != "Command outcome unconfirmed. Check before retrying." {
		t.Fatalf("%v", err)
	}
	if _, err := session.keep("r1"); err == nil {
		t.Fatal("the session closed with the failed run")
	}
}
