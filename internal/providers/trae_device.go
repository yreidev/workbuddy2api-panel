// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

package providers

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

const traeStorageDIDPrefix = "iCubeAuthInfo://icube-dc:"

var traeStorageDIDPattern = regexp.MustCompile(`iCubeAuthInfo://icube-dc:([0-9]+)`)

var errInvalidTraeDeviceID = errors.New("Trae 设备 ID (did) 需要 15～19 位正整数（首位非 0），或粘贴 storage.json 中的 iCubeAuthInfo://icube-dc:<did>")

func isTraeNumericDeviceID(s string) bool {
	if len(s) < 15 || len(s) > 19 || s[0] < '1' || s[0] > '9' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	return err == nil && v > 0
}

// ParseTraeDeviceID 解析用户输入的 Trae 客户端设备 ID：支持纯十进制数字、
// iCubeAuthInfo://icube-dc:<did> 键名，或整份官方客户端 storage.json 文本。
func ParseTraeDeviceID(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if isTraeNumericDeviceID(s) {
		return s, nil
	}
	var candidates []string
	addCandidate := func(id string) {
		id = strings.TrimSpace(id)
		for _, existing := range candidates {
			if existing == id {
				return
			}
		}
		candidates = append(candidates, id)
	}
	if strings.HasPrefix(s, "{") {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(s), &obj); err == nil {
			for k := range obj {
				if after, ok := strings.CutPrefix(k, traeStorageDIDPrefix); ok {
					addCandidate(after)
				}
			}
		}
	}
	if len(candidates) == 0 {
		for _, m := range traeStorageDIDPattern.FindAllStringSubmatch(s, -1) {
			addCandidate(m[1])
		}
	}
	if len(candidates) == 0 {
		return "", errInvalidTraeDeviceID
	}
	if len(candidates) > 1 {
		return "", errors.New("检测到多个不同的 Trae 设备 ID，请单独填写该账号对应的 15～19 位数字 did")
	}
	if !isTraeNumericDeviceID(candidates[0]) {
		return "", errInvalidTraeDeviceID
	}
	return candidates[0], nil
}

// newTraeDeviceID 生成 16 位十进制随机设备 ID（首位非 0），与 libsscronet.so 有符号 int64 解析对齐。
func newTraeDeviceID() (string, error) {
	var buf [16]byte
	first, err := rand.Int(rand.Reader, big.NewInt(9))
	if err != nil {
		return "", err
	}
	buf[0] = byte('1' + first.Int64())
	ten := big.NewInt(10)
	for i := 1; i < len(buf); i++ {
		d, err := rand.Int(rand.Reader, ten)
		if err != nil {
			return "", err
		}
		buf[i] = byte('0' + d.Int64())
	}
	return string(buf[:]), nil
}

// resolveTraeCheckinDeviceID 按优先级选取签到请求携带的 x-device-id，并返回是否为显式绑定的客户端 did。
// 存量 UUIDv4 凭证按账号身份确定性派生固定 16 位数字，不覆盖原 Credential.DeviceID，也不随失败轮换。
func resolveTraeCheckinDeviceID(checkinDID string, c Credential) (string, bool) {
	if isTraeNumericDeviceID(checkinDID) {
		return checkinDID, true
	}
	if isTraeNumericDeviceID(c.DeviceID) {
		return c.DeviceID, false
	}
	seed := c.UID
	if seed == "" {
		seed = c.DeviceID
	}
	sum := sha256.Sum256([]byte("trae-checkin-did:" + seed))
	var buf [16]byte
	v1 := binary.BigEndian.Uint64(sum[:8])
	v2 := binary.BigEndian.Uint64(sum[8:16])
	buf[0] = byte('1' + (v1 % 9))
	v1 /= 9
	for i := 1; i < 8; i++ {
		buf[i] = byte('0' + (v1 % 10))
		v1 /= 10
	}
	for i := 8; i < 16; i++ {
		buf[i] = byte('0' + (v2 % 10))
		v2 /= 10
	}
	return string(buf[:]), false
}

// 设备辅助实现改写自 cli2api（MIT，Copyright (c) 2026 caigee-cmd），许可见本目录 NOTICE。
// 设备信息与签名文本按 cli2api 5224c100 的协议记录实现，来源见 docs/official-client.md。
func traeDevice(c Credential) (map[string]any, error) {
	// 官方对取不到的硬件字段发空字符串，Linux OSVersion 读取失败时回落 Linux。
	// 不采集网关宿主的姓名、主机名和硬件信息，持久化身份与私钥保持原值。
	info := map[string]any{"DeviceID": c.DeviceID, "MachineID": c.MachineID, "PlatformCode": "IDE_PC", "DeviceType": "PC", "DeviceName": "", "DeviceModel": "", "ClientVersion": traeVersion, "DeviceBrand": "", "DeviceCPU": "", "OSInfo": "linux", "OSVersion": "Linux"}
	if c.DeviceKey != "" {
		key, err := traePrivateKey(c.DeviceKey)
		if err != nil {
			return nil, err
		}
		raw, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
		if err != nil {
			return nil, err
		}
		info["DevicePublicKey"] = string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: raw}))
	}
	return info, nil
}
func newTraeKey() (string, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", err
	}
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})), nil
}
func traePrivateKey(raw string) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(raw))
	if block == nil {
		return nil, errors.New("Trae 设备密钥不是 PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("Trae 设备密钥不是 PKCS8 私钥")
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("Trae 设备密钥必须是 P-256 私钥")
	}
	return key, nil
}
func traeProof(c Credential, path, nonce string, timestamp int64) (string, error) {
	key, err := traePrivateKey(c.DeviceKey)
	if err != nil {
		return "", err
	}
	payload := strings.Join([]string{"POST", path, c.ClientID, c.RefreshToken, fmt.Sprint(timestamp), nonce}, "\n")
	digest := sha256.Sum256([]byte(payload))
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}
