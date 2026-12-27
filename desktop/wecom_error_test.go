package main

import (
	"errors"
	"testing"
)

func TestWeComErrorStaysUntilListeningRecovers(t *testing.T) {
	svc := &WeComService{}
	want := func(step, text string) {
		t.Helper()
		if svc.lastErr != text {
			t.Fatalf("%s: got %q, want %q", step, svc.lastErr, text)
		}
	}
	svc.setErr("扫描失败的原因")
	svc.reportTick(errWeComNoKey)
	want("the reason of a failed scan was replaced", "扫描失败的原因")
	svc.reportTick(errors.New("解密失败"))
	want("listening error is not shown", "解密失败")
	svc.reportTick(nil)
	want("error is still shown after recovery", "")
	svc.setErr("还原失败")
	svc.reportTick(nil)
	want("an unrelated error was cleared", "还原失败")
}
