// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package panel

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestImportBatchFiles(t *testing.T) {
	p, dir := newIOPanel(t)
	const first = `{"uid":"fake-a","access_token":"test-first","refresh_token":"test-refresh","nickname":"] ["}`
	const second = `{"uid":"fake-b","access_token":"test-second","refresh_token":"test-refresh"}`
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, data := range []string{
		" \ufeff[[" + first + "], [null]]\n\ufeff [" + second + "][]",
		`[{"uid":"not-saved","access_token":"mock","refresh_token":"mock"}][broken`,
		strings.Replace(first, "test-first", "test-duplicate", 1),
		`[{"id":"private-value"}]`,
		strings.Replace(second, "fake-b", "fake-c", 1),
	} {
		fw, err := mw.CreateFormFile("file", "private-name.json")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = fw.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/panel/api/import", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	var out struct {
		Imported, Skipped, Duplicates, Total int
		Failed                               int `json:"failed_files"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.Imported != 3 || out.Total != 6 || out.Skipped != 3 || out.Duplicates != 1 || out.Failed != 1 {
		t.Fatal(rec.Body)
	}
	for _, want := range []string{"文件 1 · 数组 1[2][1]", "文件 2 · 第 2 段", "文件 3", "文件 4"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("缺少 %s：%s", want, rec.Body)
		}
	}
	for _, secret := range []string{"private-", "test-", "fake-", "broken"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Error("响应泄露输入")
		}
	}
	if loadAuth(t, dir, "fake-c").UID != "fake-c" || loadAuth(t, dir, "fake-a").AccessToken != "test-first" || loadAuth(t, dir, "fake-b").AccessToken != "test-second" {
		t.Error("多文件顺序错误")
	}
}
func TestImportBatchBoundaries(t *testing.T) {
	for _, bad := range []string{"", "\ufeff [] []", "{}{}", "{}[]", "[]{}", "[] , []", "[[{}],]", "[{}]garbage", strings.Repeat("[", 33) + "{}" + strings.Repeat("]", 33)} {
		if items, err := splitImportItems([]byte(bad)); err == nil || len(items) > 0 {
			t.Error("应整份拒绝损坏或空文件")
		}
	}
	for _, path := range []string{"/panel/api/import", "/panel/api/import/cockpit"} {
		p := New(Config{APIKey: "fictional-test-key"})
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, httptest.NewRequest("POST", path, nil))
		if rec.Code != 401 {
			t.Errorf("%s 未鉴权：%d", path, rec.Code)
		}
	}
}
func TestImportCombinedSizeLimit(t *testing.T) {
	p, _ := newIOPanel(t)
	req := httptest.NewRequest("POST", "/panel/api/import", nil)
	req.MultipartForm = &multipart.Form{File: map[string][]*multipart.FileHeader{"file": {{Size: 32 << 20}, {Size: 1}}}}
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Code != 413 {
		t.Errorf("文件合计超限，应拒绝上传：%d", rec.Code)
	}
}
