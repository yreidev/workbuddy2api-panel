// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

// stream_interrupted_test.go 钉住「上游读失败 ≠ 客户端断开」：客户端请求 ctx 没取消
// 时，StreamHint 要给已开流的客户端补齐 SSE 边界与 finish_reason=length 截断终态；
// 客户端已走（请求 ctx 已取消）或还没写出过字节时不补。
package upstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ssePrefixThenErr 先吐出 prefix，再返回 err：模拟上游流读到一半断流（看门狗掐流 /
// 连接被对端重置）。
type ssePrefixThenErr struct {
	prefix *strings.Reader
	err    error
}

func (r *ssePrefixThenErr) Read(p []byte) (int, error) {
	if r.prefix != nil {
		if n, _ := r.prefix.Read(p); n > 0 {
			return n, nil
		}
		r.prefix = nil
	}
	return 0, r.err
}

var _ io.Reader = (*ssePrefixThenErr)(nil)

const sseInterruptedFirstFrame = `data: {"id":"chatcmpl-9","object":"chat.completion.chunk","created":1700000000,"model":"glm-5.2","choices":[{"index":0,"delta":{"content":"前半段"},"finish_reason":null}]}` + "\n\n"

// TestStreamHintReadErrorEmitsTruncatedTerminal 客户端请求 ctx 完好、上游读失败
// （看门狗掐流：context canceled 且带 ErrIdleWatchdog）：已透传的帧照旧，流尾补
// finish_reason=length 与 [DONE]，返回 *StreamInterruptedError 供上层区别于客户端断开。
func TestStreamHintReadErrorEmitsTruncatedTerminal(t *testing.T) {
	readErr := fmt.Errorf("%w: %w", ErrIdleWatchdog, context.Canceled)
	rec := httptest.NewRecorder()
	err := StreamHint(rec, &ssePrefixThenErr{prefix: strings.NewReader(sseInterruptedFirstFrame), err: readErr}, nil,
		WithRequestContext(context.Background()))

	var interrupted *StreamInterruptedError
	if !errors.As(err, &interrupted) {
		t.Fatalf("err=%T %v，应为 *StreamInterruptedError", err, err)
	}
	if !interrupted.Wrote || !interrupted.TerminalWritten || interrupted.Frames != 1 {
		t.Fatalf("StreamInterruptedError=%+v，应 Wrote/TerminalWritten 且 Frames=1", interrupted)
	}
	if !IsIdleWatchdog(err) || !errors.Is(err, context.Canceled) {
		t.Fatalf("错误链应同时认出空闲看门狗与 context.Canceled：%v", err)
	}

	body := rec.Body.String()
	if !strings.Contains(body, "前半段") {
		t.Fatalf("已收到的正文帧应照常透传：%q", body)
	}
	finishAt := strings.Index(body, `"finish_reason":"length"`)
	if finishAt < 0 {
		t.Fatalf("上游断流应补 finish_reason=length 的截断终态：%q", body)
	}
	doneAt := strings.Index(body, "data: [DONE]")
	if doneAt < finishAt {
		t.Fatalf("截断终态之后应补 data: [DONE]：%q", body)
	}
	if strings.Count(body, "data: [DONE]") != 1 {
		t.Fatalf("[DONE] 应恰好一个：%q", body)
	}
	terminalFrame := body[finishAt:doneAt]
	if !strings.Contains(terminalFrame, `"id":"chatcmpl-9"`) || !strings.Contains(terminalFrame, `"model":"glm-5.2"`) {
		t.Fatalf("截断终态本身应沿用同流 id/model：%q", terminalFrame)
	}
}

// TestStreamHintReadErrorBeforeAnyFrameWritesNothing 一帧都没写出过就读失败：不补
// 任何字节（响应还没提交，调用方还能回普通 JSON 错误）。
func TestStreamHintReadErrorBeforeAnyFrameWritesNothing(t *testing.T) {
	rec := httptest.NewRecorder()
	err := StreamHint(rec, &ssePrefixThenErr{err: context.Canceled}, nil, WithRequestContext(context.Background()))
	var interrupted *StreamInterruptedError
	if !errors.As(err, &interrupted) {
		t.Fatalf("err=%T %v，应为 *StreamInterruptedError", err, err)
	}
	if interrupted.Wrote || interrupted.TerminalWritten {
		t.Fatalf("一帧都没写出过时不应补终态：%+v", interrupted)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("还没写出过帧就不该向客户端写任何字节：%q", rec.Body.String())
	}
}

// TestStreamHintReadErrorClientGoneSkipsTerminal 请求 ctx 已取消（客户端走了）：
// 读错误同样是 context canceled，但不补截断终态、不补 [DONE]。
func TestStreamHintReadErrorClientGoneSkipsTerminal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rec := httptest.NewRecorder()
	err := StreamHint(rec, &ssePrefixThenErr{prefix: strings.NewReader(sseInterruptedFirstFrame), err: context.Canceled}, nil,
		WithRequestContext(ctx))
	var interrupted *StreamInterruptedError
	if !errors.As(err, &interrupted) {
		t.Fatalf("err=%T %v，应为 *StreamInterruptedError", err, err)
	}
	if !interrupted.Wrote || interrupted.TerminalWritten {
		t.Fatalf("客户端已走不应补截断终态：%+v", interrupted)
	}
	body := rec.Body.String()
	if strings.Contains(body, `"finish_reason":"length"`) || strings.Contains(body, "data: [DONE]") {
		t.Fatalf("客户端已走不应再写截断终态或 [DONE]：%q", body)
	}
}

// TestStreamHintReadErrorAfterUpstreamFinishKeepsFinish 上游已经给过 finish_reason
// 之后才读失败：不改写、不重复补 length，只补 [DONE]。
func TestStreamHintReadErrorAfterUpstreamFinishKeepsFinish(t *testing.T) {
	const first = sseInterruptedFirstFrame +
		`data: {"id":"chatcmpl-9","object":"chat.completion.chunk","created":1700000000,"model":"glm-5.2","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n"
	rec := httptest.NewRecorder()
	err := StreamHint(rec, &ssePrefixThenErr{prefix: strings.NewReader(first), err: context.Canceled}, nil,
		WithRequestContext(context.Background()))
	var interrupted *StreamInterruptedError
	if !errors.As(err, &interrupted) {
		t.Fatalf("err=%T %v，应为 *StreamInterruptedError", err, err)
	}
	if !interrupted.TerminalWritten {
		t.Fatalf("上游已给过 finish_reason、补了 [DONE] 也算终态已送达：%+v", interrupted)
	}
	body := rec.Body.String()
	if strings.Contains(body, `"finish_reason":"length"`) {
		t.Fatalf("上游已经给出收尾时不应追加 length：%q", body)
	}
	if strings.Count(body, "data: [DONE]") != 1 {
		t.Fatalf("[DONE] 应恰好一个：%q", body)
	}
}

// TestStreamHintReadErrorAfterErrorFrameKeepsError 上游已发过 error 帧之后再断流：
// 不补 finish_reason=length，只补 [DONE]。
func TestStreamHintReadErrorAfterErrorFrameKeepsError(t *testing.T) {
	const first = `data: {"error":{"message":"rate limit","code":"6004"}}` + "\n\n"
	rec := httptest.NewRecorder()
	err := StreamHint(rec, &ssePrefixThenErr{prefix: strings.NewReader(first), err: context.Canceled}, nil,
		WithRequestContext(context.Background()))
	var interrupted *StreamInterruptedError
	if !errors.As(err, &interrupted) {
		t.Fatalf("err=%T %v，应为 *StreamInterruptedError", err, err)
	}
	if !interrupted.Wrote || !interrupted.TerminalWritten {
		t.Fatalf("interrupted=%+v", interrupted)
	}
	body := rec.Body.String()
	if strings.Contains(body, `"finish_reason":"length"`) {
		t.Fatalf("上游已给 error 帧时不应再补 length：%q", body)
	}
	if strings.Count(body, "data: [DONE]") != 1 {
		t.Fatalf("[DONE] 应恰好一个：%q", body)
	}
}

// TestStreamHintReadErrorAfterPartialCommentSeparatesTerminal 截断发生在未换行的 SSE
// 注释行中间时，补发的截断终态前必须先补齐事件边界，不能被注释行吞掉。
func TestStreamHintReadErrorAfterPartialCommentSeparatesTerminal(t *testing.T) {
	const first = sseInterruptedFirstFrame + ": ping"
	rec := httptest.NewRecorder()
	err := StreamHint(rec, &ssePrefixThenErr{prefix: strings.NewReader(first), err: context.Canceled}, nil,
		WithRequestContext(context.Background()))
	var interrupted *StreamInterruptedError
	if !errors.As(err, &interrupted) {
		t.Fatalf("err=%T %v，应为 *StreamInterruptedError", err, err)
	}
	if !interrupted.Wrote || !interrupted.TerminalWritten {
		t.Fatalf("interrupted=%+v", interrupted)
	}
	body := rec.Body.String()
	if !strings.Contains(body, ": ping\n\ndata: ") {
		t.Fatalf("未换行的注释行后应先补齐空行再写截断终态：%q", body)
	}
	if !strings.Contains(body, `"finish_reason":"length"`) || strings.Count(body, "data: [DONE]") != 1 {
		t.Fatalf("应包含独立截断终态与 [DONE]：%q", body)
	}
}

// TestStreamHintReadErrorCommentOnlyTerminates 仅写出过 SSE 注释行（0 数据帧）时
// 响应头已提交，Wrote=true 且应补齐空行、写截断终态与 [DONE]。
func TestStreamHintReadErrorCommentOnlyTerminates(t *testing.T) {
	rec := httptest.NewRecorder()
	err := StreamHint(rec, &ssePrefixThenErr{prefix: strings.NewReader(": keepalive\n"), err: context.Canceled}, nil,
		WithRequestContext(context.Background()))
	var interrupted *StreamInterruptedError
	if !errors.As(err, &interrupted) {
		t.Fatalf("err=%T %v，应为 *StreamInterruptedError", err, err)
	}
	if !interrupted.Wrote || interrupted.Frames != 0 || !interrupted.TerminalWritten {
		t.Fatalf("interrupted=%+v", interrupted)
	}
	body := rec.Body.String()
	if !strings.Contains(body, ": keepalive\n\ndata: ") || !strings.Contains(body, `"finish_reason":"length"`) {
		t.Fatalf("仅注释行后断流应补齐空行并输出独立截断终态：%q", body)
	}
}

type failAfterNWrites struct {
	h      http.Header
	remain int
}

func (w *failAfterNWrites) Header() http.Header {
	if w.h == nil {
		w.h = http.Header{}
	}
	return w.h
}
func (w *failAfterNWrites) WriteHeader(int) {}
func (w *failAfterNWrites) Write(p []byte) (int, error) {
	if w.remain <= 0 {
		return 0, errors.New("write failed")
	}
	w.remain--
	return len(p), nil
}

// TestStreamHintReadErrorWriteFailureDoesNotMarkTerminalWritten 补写终态时写出失败，
// TerminalWritten 必须保持 false。
func TestStreamHintReadErrorWriteFailureDoesNotMarkTerminalWritten(t *testing.T) {
	w := &failAfterNWrites{remain: 1} // 只放行首帧，补写终态时失败
	err := StreamHint(w, &ssePrefixThenErr{prefix: strings.NewReader(sseInterruptedFirstFrame), err: context.Canceled}, nil,
		WithRequestContext(context.Background()))
	var interrupted *StreamInterruptedError
	if !errors.As(err, &interrupted) {
		t.Fatalf("err=%T %v，应为 *StreamInterruptedError", err, err)
	}
	if !interrupted.Wrote || interrupted.TerminalWritten {
		t.Fatalf("补写终态失败时 TerminalWritten 应为 false：%+v", interrupted)
	}
}
