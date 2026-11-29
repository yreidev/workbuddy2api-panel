// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package usage

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBillingUnitsAndPairedTokens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	r := New(path)
	now := time.Now().Add(-100 * 24 * time.Hour)
	for _, realm := range []string{"cn", "qoder:cn", "qoder:global", "traework:cn"} {
		// 同一个账号 ID、模型和密钥也必须按费用单位隔离。
		r.Add(now, realm, "same", "same", Delta{Credit: 0.125, HasCredit: true, PromptTokens: 100, HasPromptTokens: true, Key: "key"}, true)
		r.Add(now.Add(time.Hour), realm, "same", "same", Delta{Credit: 1, HasCredit: true, Key: "key"}, false)
		r.Add(now, realm, "same", "same", Delta{TokensUnknown: true, Key: "key"}, false)
	}
	r.Rollup(time.Now())
	r.Save()
	loaded := New(path)
	snap := loaded.Snapshot(0, nil)
	if snap.Totals.Credits != 0 || snap.Totals.CreditSamples != 0 || len(snap.Totals.CreditByUnit) != 4 || len(snap.CreditByAccount) != 4 || len(snap.CreditByModel) != 4 {
		t.Fatalf("费用单位混算 %+v", snap)
	}
	for _, unit := range snap.Totals.CreditByUnit {
		if unit.Credits != 1.125 || unit.CreditSamples != 2 || unit.CreditTokens != 100 || unit.CreditsPer1MTokens != 1250 {
			t.Fatalf("仅费用样本污染每M费用 %+v", unit)
		}
	}
	one := loaded.SnapshotWindow(Window{Target: "qoder:cn", Key: "key", KeySet: true}, nil, nil)
	if len(one.ByAccount) != 1 || one.ByAccount[0].Realm != "qoder:cn" || len(one.ByAccount[0].Realms) != 0 {
		t.Fatal("筛选后仍包含其他上游", one.ByAccount)
	}
	if one.Totals.Credits != 1.125 || one.Totals.CreditUnit != "qoder:cn:credits" || one.Totals.Requests != 3 {
		t.Fatalf("单平台费用筛选错误 %+v", one.Totals)
	}
	if other := loaded.SnapshotWindow(Window{Target: "qoder:cn", Key: "other", KeySet: true}, nil, nil); other.Totals.Requests != 0 {
		t.Fatal("密钥费用越权")
	}
}

func TestBillingV5MigrationPreservesLegacyCredit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	if err := os.WriteFile(path, []byte(`{"version":5,"buckets":[{"s":"d:2026-01-01","r":"cn","u":"fixture","m":"model","q":1,"cr":0.125,"cn":1,"ct":100}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	r := New(path)
	snap := r.Snapshot(0, nil)
	r.Save()
	again := New(path).Snapshot(0, nil)
	if snap.Totals.Credits != 0.125 || again.Totals.Credits != 0.125 || again.Totals.CreditsPer1MTokens != 1250 || again.Totals.CreditUnit != "workbuddy:credits" {
		t.Fatal("历史费用迁移丢失或变换单位", again.Totals)
	}
}

func TestCreditNormalizationAndLegacyData(t *testing.T) {
	t.Run("归一化边界与小额精度", func(t *testing.T) {
		for _, tc := range []struct {
			in, want float64
		}{
			{181.52000000000004, 181.52},
			{0.1 + 0.2, 0.3},
			{0.6 + 0.7, 1.3},
			{1_000_000 + 0.1 + 0.2, 1_000_000.3},
			{0.000012345, 0.000012345},
			{1e-7, 1e-7},
			{1e-8, 1e-8},
			{1e-12, 1e-12},
			{1 << 53, 1 << 53},
			{math.Copysign(0, -1), 0},
			{math.NaN(), 0},
			{math.Inf(1), 0},
			{math.Inf(-1), 0},
		} {
			if got := NormalizeCredit(tc.in); got != tc.want {
				t.Fatalf("NormalizeCredit(%v) = %v, 期望 %v", tc.in, got, tc.want)
			}
		}
	})

	t.Run("多次累加与跨桶折叠无尾差且保留小额", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "usage.json")
		r := New(path)
		base := time.Now().Add(-100 * 24 * time.Hour).Truncate(time.Hour)
		for i := range 1000 {
			ts := base.Add(time.Duration(i%4) * time.Hour)
			r.Add(ts, "cn", "acct-main", "glm-5", Delta{Credit: 0.18152, HasCredit: true, TotalTokens: 1000, HasTotal: true}, true)
		}
		r.Add(base, "qoder:cn", "acct-micro", "qoder-m", Delta{Credit: 0.000012345, HasCredit: true, TotalTokens: 100, HasTotal: true}, true)
		r.Add(base.Add(time.Hour), "qoder:global", "acct-nano", "qoder-m", Delta{Credit: 1e-8, HasCredit: true, TotalTokens: 100, HasTotal: true}, true)

		r.Rollup(time.Now())
		if err := r.Save(); err != nil {
			t.Fatal(err)
		}
		loaded := New(path)
		wb := loaded.SnapshotWindow(Window{Target: "workbuddy:cn"}, nil, nil)
		if wb.Totals.Credits != 181.52 || wb.Totals.CreditsPer1MTokens != 181.52 || len(wb.CreditByAccount) != 1 || wb.CreditByAccount[0].Credits != 181.52 {
			t.Fatalf("WorkBuddy 累加或折叠残留浮点尾差: %+v %+v", wb.Totals, wb.CreditByAccount)
		}
		micro := loaded.SnapshotWindow(Window{Target: "qoder:cn"}, nil, nil)
		if micro.Totals.Credits != 0.000012345 {
			t.Fatalf("小额扣费精度丢失: %+v", micro.Totals)
		}
		nano := loaded.SnapshotWindow(Window{Target: "qoder:global"}, nil, nil)
		if nano.Totals.Credits != 1e-8 {
			t.Fatalf("极小扣费被抹零或改变: %+v", nano.Totals)
		}
	})

	t.Run("磁盘已有浮点尾差历史文件读取即干净", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "usage.json")
		raw := `{"version":6,"buckets":[{"s":"d:2026-02-01","r":"cn","u":"fixture-u","m":"glm-5","q":10,"cr":181.52000000000004,"cn":10,"ct":1000000,"cp":181.52000000000004}]}`
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		snap := New(path).Snapshot(0, nil)
		if snap.Totals.Credits != 181.52 || snap.Totals.CreditsPer1MTokens != 181.52 {
			t.Fatalf("历史脏数据未在加载聚合时归一化: %+v", snap.Totals)
		}
		if len(snap.CreditByAccount) != 1 || snap.CreditByAccount[0].Credits != 181.52 || len(snap.CreditByModel) != 1 || snap.CreditByModel[0].Credits != 181.52 {
			t.Fatalf("账号或模型维度仍带尾差: acct=%+v model=%+v", snap.CreditByAccount, snap.CreditByModel)
		}
	})

	t.Run("相等扣费排序不因跨桶尾差反转", func(t *testing.T) {
		r := New("")
		now := time.Now().Truncate(time.Hour)
		// 单桶 0.3（500 tok）应排在跨桶 0.1+0.2（共 100 tok）前面，不能因 0.30000000000000004 > 0.3 倒序。
		r.Add(now, "cn", "acct-single", "m", Delta{Credit: 0.3, HasCredit: true, TotalTokens: 500, HasTotal: true}, true)
		r.Add(now, "cn", "acct-split", "m", Delta{Credit: 0.1, HasCredit: true, TotalTokens: 50, HasTotal: true}, true)
		r.Add(now.Add(-time.Hour), "cn", "acct-split", "m", Delta{Credit: 0.2, HasCredit: true, TotalTokens: 50, HasTotal: true}, true)

		snap := r.Snapshot(0, nil)
		if len(snap.CreditByAccount) != 2 {
			t.Fatalf("期望 2 个账号行，得到 %+v", snap.CreditByAccount)
		}
		if snap.CreditByAccount[0].Key != "acct-single" || snap.CreditByAccount[0].Credits != 0.3 || snap.CreditByAccount[1].Key != "acct-split" || snap.CreditByAccount[1].Credits != 0.3 {
			t.Fatalf("相等积分排序受尾差干扰: %+v", snap.CreditByAccount)
		}
	})
}
