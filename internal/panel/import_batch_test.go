// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package panel

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, n := range []int{maxImportBytes, 1} {
		fw, err := mw.CreateFormFile("file", "big.json")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(bytes.Repeat([]byte(" "), n)); err != nil {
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
	if rec.Code != 413 {
		t.Errorf("文件合计超限，应拒绝上传：%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestImportMaxFilesBoundary(t *testing.T) {
	p, _ := newIOPanel(t)
	buildReq := func(fileCount int) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for i := 0; i < fileCount; i++ {
			fw, err := mw.CreateFormFile("file", fmt.Sprintf("%d.json", i+1))
			if err != nil {
				t.Fatal(err)
			}
			// 全部重复同一个合成账号（第 1 份入池，其余 999 份判重），避免测 1000 次写盘与节拍等待，同时实测 1001 multipart parts。
			if _, err := fw.Write([]byte(`{"uid":"u-batch-cap","access_token":"at","refresh_token":"rt"}`)); err != nil {
				t.Fatal(err)
			}
		}
		if err := mw.WriteField("proxy_pool", "-"); err != nil {
			t.Fatal(err)
		}
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/panel/api/import", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, req)
		return rec
	}

	// 1000 文件 + proxy_pool = 1001 multipart parts：应完整接收，不被 ParseMultipartForm 默认 1000 parts 截断。
	recOK := buildReq(maxImportFiles)
	var out struct {
		Imported, Duplicates, Total int
	}
	if recOK.Code != 200 || json.Unmarshal(recOK.Body.Bytes(), &out) != nil || out.Imported != 1 || out.Duplicates != maxImportFiles-1 || out.Total != maxImportFiles {
		t.Fatalf("1000 文件 + proxy_pool 应正常通过: code=%d body=%s", recOK.Code, recOK.Body.String())
	}

	// 1001 文件：明确返回 400 单批最多 1000 个文件。
	recOver := buildReq(maxImportFiles + 1)
	if recOver.Code != 400 || !strings.Contains(recOver.Body.String(), "单批最多 1000 个文件") {
		t.Fatalf("1001 文件应回 400 文件数超限: code=%d body=%s", recOver.Code, recOver.Body.String())
	}
}
