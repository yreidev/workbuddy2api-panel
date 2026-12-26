// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package upstream

import (
	"net/http"
	"strconv"
	"testing"
	"time"
)

// TestUserResourceSummaryFiltersExpiryAndExpiring 免费版刚升级付费套餐时，免费包明细仍可能返回
// 未计入汇总的体验版（TCACA_code_008_cfWoLwvjU4，500 分且更早到期）。最早到期批次与快过期窗口
// 必须与上游汇总保持同一口径，排除未出现在汇总 Packages[].PackageCode 中的包（issue #34）。
func TestUserResourceSummaryFiltersExpiryAndExpiring(t *testing.T) {
	old := billingRetryDelay
	billingRetryDelay = 0
	t.Cleanup(func() { billingRetryDelay = old })

	now := time.Now().In(softRateResetLoc)
	trialEnd := now.Add(3 * 24 * time.Hour).Truncate(time.Second)
	actSoonEnd := now.Add(10 * 24 * time.Hour).Truncate(time.Second)
	actLateEnd := now.Add(25 * 24 * time.Hour).Truncate(time.Second)
	advEnd := now.Add(20 * 24 * time.Hour).Truncate(time.Second)
	bonusEnd := now.Add(30 * 24 * time.Hour).Truncate(time.Second)

	f := newUpFake(t)
	f.on(http.MethodPost, resourceSummaryPath, 200, `{"code":0,"data":{"IsPaidUser":true,"SubscriptionPackageCode":"TCACA_code_026_BaESVICNoi","Packages":[`+
		`{"PackageCode":"TCACA_code_007_nzdH5h4Nl0","CycleTotalCapacity":"2852","CycleRemainCapacity":"1938.45000166"},`+
		`{"PackageCode":"TCACA_code_026_BaESVICNoi","CycleTotalCapacity":"4000","CycleRemainCapacity":"4000"},`+
		`{"PackageCode":"TCACA_code_028_NtpWi0jzXs","CycleTotalCapacity":"5000","CycleRemainCapacity":"5000"}`+
		`]}}`)
	f.on(http.MethodPost, resourcePaidPath, 200, resourceList(
		cyclePkg("高级版", 4000, 4000, `"PackageCode":"TCACA_code_026_BaESVICNoi","CycleEndTime":"`+advEnd.Format(packageEndLayout)+`"`),
	))
	f.on(http.MethodPost, resourceFreePath, 200, resourceList(
		cyclePkg("Buddy AI个人体验版", 500, 500, `"PackageCode":"TCACA_code_008_cfWoLwvjU4","CycleEndTime":"`+trialEnd.Format(packageEndLayout)+`"`),
		`{"PackageName":"活动包1","PackageCode":"TCACA_code_007_nzdH5h4Nl0","CycleCapacitySizePrecise":"100","CycleCapacityRemainPrecise":"38.45000166","DeductionEndTime":`+strconv.FormatInt(actSoonEnd.UnixMilli(), 10)+`}`,
		`{"PackageName":"活动包2","PackageCode":"TCACA_code_007_nzdH5h4Nl0","CycleCapacitySizePrecise":"2752","CycleCapacityRemainPrecise":"1900","DeductionEndTime":`+strconv.FormatInt(actLateEnd.UnixMilli(), 10)+`}`,
		cyclePkg("赠包", 5000, 5000, `"PackageCode":"TCACA_code_028_NtpWi0jzXs","CycleEndTime":"`+bonusEnd.Format(packageEndLayout)+`"`),
	))

	remain, total, expiring, earliestAt, earliestRemaining, err := upClient(f).UserResourceDetailedWithExpiry(upAuth(), 7*24*time.Hour)
	if err != nil {
		t.Fatalf("UserResourceDetailedWithExpiry err = %v", err)
	}
	if remain != 10938 || total != 11852 {
		t.Fatalf("remain/total = %d/%d，want 10938/11852", remain, total)
	}
	if expiring != 0 {
		t.Fatalf("未计入汇总的体验版不应算入快过期窗口：expiring=%d，want 0", expiring)
	}
	if earliestRemaining != 38 || !earliestAt.Equal(actSoonEnd) {
		t.Fatalf("earliest = %v/%d，want %v/38", earliestAt, earliestRemaining, actSoonEnd)
	}
}

// TestUserResourceSummaryFallbackSuppressesLowerPlanBase 汇总请求失败（404）时，
// 回退逐包口径仍按官方 excludeSuppressedPlanBase 排除被压低的体验版订阅档，避免最早到期与快过期窗口漂移。
func TestUserResourceSummaryFallbackSuppressesLowerPlanBase(t *testing.T) {
	old := billingRetryDelay
	billingRetryDelay = 0
	t.Cleanup(func() { billingRetryDelay = old })

	now := time.Now().In(softRateResetLoc)
	trialEnd := now.Add(3 * 24 * time.Hour).Truncate(time.Second)
	actEnd := now.Add(10 * 24 * time.Hour).Truncate(time.Second)
	advEnd := now.Add(20 * 24 * time.Hour).Truncate(time.Second)

	f := newUpFake(t)
	f.on(http.MethodPost, resourceSummaryPath, 404, `{"code":404,"msg":"not found"}`)
	f.on(http.MethodPost, resourcePaidPath, 200, resourceList(
		cyclePkg("高级版", 4000, 4000, `"PackageCode":"TCACA_code_026_BaESVICNoi","CycleEndTime":"`+advEnd.Format(packageEndLayout)+`"`),
	))
	f.on(http.MethodPost, resourceFreePath, 200, resourceList(
		cyclePkg("Buddy AI个人体验版", 500, 500, `"PackageCode":"TCACA_code_008_cfWoLwvjU4","CycleEndTime":"`+trialEnd.Format(packageEndLayout)+`"`),
		`{"PackageName":"活动包","PackageCode":"TCACA_code_007_nzdH5h4Nl0","CycleCapacitySizePrecise":"100","CycleCapacityRemainPrecise":"38","DeductionEndTime":`+strconv.FormatInt(actEnd.UnixMilli(), 10)+`}`,
	))

	remain, total, expiring, earliestAt, earliestRemaining, err := upClient(f).UserResourceDetailedWithExpiry(upAuth(), 7*24*time.Hour)
	if err != nil {
		t.Fatalf("UserResourceDetailedWithExpiry err = %v", err)
	}
	if remain != 4038 || total != 4100 {
		t.Fatalf("remain/total = %d/%d，want 4038/4100", remain, total)
	}
	if expiring != 0 {
		t.Fatalf("被压低的免费月包不应进入快过期窗口：expiring=%d，want 0", expiring)
	}
	if earliestRemaining != 38 || !earliestAt.Equal(actEnd) {
		t.Fatalf("earliest = %v/%d，want %v/38", earliestAt, earliestRemaining, actEnd)
	}
}

// TestUserResourceSummaryEmptyPackagesClearsExpiry 汇总返回空档位（余额 0）时，
// 不应残留非零的 earliestAt。
func TestUserResourceSummaryEmptyPackagesClearsExpiry(t *testing.T) {
	old := billingRetryDelay
	billingRetryDelay = 0
	t.Cleanup(func() { billingRetryDelay = old })

	soonEnd := time.Now().In(softRateResetLoc).Add(48 * time.Hour).Format(packageEndLayout)
	f := newUpFake(t)
	f.onResources(`{"Packages":[]}`,
		cyclePkg("残留包", 500, 500, `"PackageCode":"TCACA_code_008_cfWoLwvjU4","CycleEndTime":"`+soonEnd+`"`))

	remain, total, expiring, earliestAt, earliestRemaining, err := upClient(f).UserResourceDetailedWithExpiry(upAuth(), 7*24*time.Hour)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if remain != 0 || total != 0 || expiring != 0 || earliestRemaining != 0 || !earliestAt.IsZero() {
		t.Fatalf("remain=%d total=%d expiring=%d earliest=%v/%d，应全为零值", remain, total, expiring, earliestAt, earliestRemaining)
	}
}

// TestUserResourceSummaryWithoutPackageCodeFallsBack 汇总档位缺少 PackageCode 时，
// 回退逐包统计（不因空包代码把有效包全部滤掉）。
func TestUserResourceSummaryWithoutPackageCodeFallsBack(t *testing.T) {
	old := billingRetryDelay
	billingRetryDelay = 0
	t.Cleanup(func() { billingRetryDelay = old })

	soonEnd := time.Now().In(softRateResetLoc).Add(48 * time.Hour).Truncate(time.Second)
	f := newUpFake(t)
	f.onResources(`{"Packages":[{"CycleTotalCapacity":"100","CycleRemainCapacity":"40"}]}`,
		cyclePkg("活动包", 100, 60, `"PackageCode":"TCACA_code_007_nzdH5h4Nl0","DeductionEndTime":`+strconv.FormatInt(soonEnd.UnixMilli(), 10)))

	remain, total, expiring, earliestAt, earliestRemaining, err := upClient(f).UserResourceDetailedWithExpiry(upAuth(), 7*24*time.Hour)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if remain != 40 || total != 100 || expiring != 40 || earliestRemaining != 40 || !earliestAt.Equal(soonEnd) {
		t.Fatalf("remain=%d total=%d expiring=%d earliest=%v/%d", remain, total, expiring, earliestAt, earliestRemaining)
	}
}
