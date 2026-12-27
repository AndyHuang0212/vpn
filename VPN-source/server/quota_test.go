package main

import (
	"errors"
	"strings"
	"testing"
)

const gib = int64(1) << 30

func TestQuota(t *testing.T) {
	q := &Quota{WarnGB: 5000, StopGB: 8000}
	var calls []string
	fail := false
	step := func(name, month string, cur, wantGB int64, wantCall string, wantMsg string) {
		t.Helper()
		calls, q.Pending = nil, ""
		q.count(month, cur*gib)
		err := q.enforce(func(a string) error {
			calls = append(calls, a)
			if fail {
				return errors.New("失敗")
			}
			return nil
		})
		if (err != nil) != fail {
			t.Errorf("%s：%v", name, err)
		}
		if q.gb() != wantGB || strings.Join(calls, ",") != wantCall || (wantMsg == "") != (q.Pending == "") || !strings.Contains(q.Pending, wantMsg) {
			t.Errorf("%s：%d GB，%v，%q", name, q.gb(), calls, q.Pending)
		}
	}
	step("第一次", "2026-12", 1000, 1000, "", "")
	step("沒有流量", "2026-12", 1000, 1000, "", "")
	step("VPN 重新啟動", "2026-12", 500, 1500, "", "")
	step("通知", "2026-12", 4500, 5500, "", "到 8000 GB")
	step("只通知一次", "2026-12", 4600, 5600, "", "")
	fail = true
	step("停用失敗", "2026-12", 7100, 8100, "stop", "")
	if q.Stopped {
		t.Error("停用失敗不能記成已停用")
	}
	fail = false
	step("停用", "2026-12", 7100, 8100, "stop", "已停用")
	step("介面不見了", "2026-12", 0, 8100, "stop", "")
	fail = true
	step("恢復失敗", "2027-01", 0, 0, "start", "")
	fail = false
	step("下個月恢復", "2027-01", 0, 0, "start", "已恢復")
	step("恢復後照常累計", "2027-01", 2, 2, "", "")

	for _, bad := range [][]string{{}, {"5"}, {"8", "8"}, {"9", "8"}, {"-1", "8"}, {"a", "8"}, {"1", "2"}, {"1", "2", "3"}, {"1", "99999999"}} {
		if q.setLimits(bad) == nil || q.StopGB != 8000 {
			t.Errorf("%v 應該被拒絕", bad)
		}
	}
	if err := q.setLimits([]string{"1", "10"}); err != nil || !q.Warned {
		t.Error("已經超過通知門檻時不用再通知", err)
	}
	step("到新的上限", "2027-01", 12, 12, "stop", "已停用")
	if err := q.setLimits([]string{"0"}); err != nil {
		t.Error(err)
	}
	step("取消上限會恢復", "2027-01", 0, 12, "start", "已恢復")
	step("沒有上限", "2027-01", 99999, 100011, "", "")
}

func TestQuotaLegacy(t *testing.T) {
	const hook = "https://discord.com/api/webhooks/1/abc"
	q := &Quota{WarnGB: 5000, StopGB: 8000}
	q.importLegacy("WARN_GB=100\r\nSTOP_GB=200\nWEBHOOK=\""+hook+"\"\n", "month=2026-12\nused=133459024\nlast=7\nwarned=1\nstopped=0\n")
	if q.WarnGB != 100 || q.StopGB != 200 || q.Webhook != hook || q.Month != "2026-12" || q.Used != 133459024 || q.Last != 7 || q.Warned || q.Stopped {
		t.Errorf("%+v", q)
	}
	q = &Quota{WarnGB: 5000, StopGB: 8000}
	q.importLegacy("", "")
	if *q != (Quota{WarnGB: 5000, StopGB: 8000}) {
		t.Errorf("%+v", q)
	}
}

func TestQuotaStore(t *testing.T) {
	st := quotaStore{t.TempDir()}
	if err := st.update(func(q *Quota) error { return q.setLimits([]string{"10", "20"}) }); err != nil {
		t.Fatal(err)
	}
	if err := st.update(func(q *Quota) error { return q.setLimits([]string{"30", "20"}) }); err == nil {
		t.Error("應該回傳錯誤")
	}
	if q, err := st.load(); err != nil || q.WarnGB != 10 || q.StopGB != 20 || q.Month == "" {
		t.Errorf("%+v %v", q, err)
	}
}

func TestWebhook(t *testing.T) {
	for v, want := range map[string]bool{
		"https://discord.com/api/webhooks/1/a": true, "https://ptb.discord.com/api/webhooks/1/a": true, "https://discordapp.com/api/webhooks/1/a": true,
		"http://discord.com/api/webhooks/1/a": false, "https://evil.com/api/webhooks/1/a": false, "https://discord.com.evil.com/api/webhooks/1/a": false,
		"https://discord.com@evil.com/api/webhooks/1/a": false, "https://evildiscord.com/api/webhooks/1/a": false, "https://discord.com/": false, "abc": false} {
		if validWebhook(v) != want {
			t.Errorf("validWebhook(%q) != %v", v, want)
		}
	}
}
