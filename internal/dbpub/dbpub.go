// Package dbpub 推荐库集中发布的格式: 服务器(cmd/hexpub)每天生成、签名后放到下载目录,
// 客户端(dbremote.go)下载 manifest → 用内置公钥验签 → 按 manifest 里的哈希下载并校验文件。
//
// 目录(每个生成规则版本一个通道, 老版本 exe 继续拿自己那一版):
//
//	<base>/v5/manifest.json             信封: {"payload": "<JSON 文本>", "sig": "<Ed25519 签名 base64>"}
//	<base>/v5/reco_db-<sha12>.json.gz   推荐库(gzip 文件; sha256 是解压后内容的)
//	<base>/v5/augicons-<sha12>.zip      全部海克斯图标(只在客户端缺图标/图标变了时下载)
package dbpub

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

const Schema = 1

// 下载与解压的上限(远大于实际: 库 2MB / gz 约 300KB, 图标包约 1.2MB)
const (
	MaxManifest = 256 << 10
	MaxDBGz     = 16 << 20
	MaxDBRaw    = 48 << 20
	MaxIconsZip = 16 << 20
	MaxIconFile = 256 << 10
	MaxIcons    = 2000
)

// Envelope manifest.json 的外层: 签名对象就是 Payload 这串字节(不做 JSON 规范化)
type Envelope struct {
	Payload string `json:"payload"`
	Sig     string `json:"sig"`
	KeyID   string `json:"kid"`
}

// File 一个发布文件
type File struct {
	Name   string `json:"file"`
	Size   int64  `json:"size"`          // 下载文件字节数
	SHA256 string `json:"sha256"`        // 库: 解压后内容的 sha256; 图标包: 文件本身的
	Raw    int64  `json:"raw,omitempty"` // 库解压后字节数
}

// Payload 一次发布的内容说明
type Payload struct {
	Schema     int               `json:"schema"`
	Channel    string            `json:"channel"`   // "v5" = 生成规则版本 5
	GenVer     int               `json:"genVer"`    // = dbgen.GenVersion
	Generated  string            `json:"generated"` // = 推荐库 generated_at(服务器北京时间; 发布端保证单调递增)
	Published  string            `json:"published"` // RFC3339, 只用于显示
	Patch      string            `json:"patch"`
	AugWRPatch string            `json:"augWrPatch,omitempty"`
	DB         File              `json:"db"`
	Icons      File              `json:"icons"`
	IconSums   map[string]string `json:"iconSums"` // 海克斯 id → 图标 png 的 sha256
	AppLatest  string            `json:"appLatest,omitempty"`
}

// KeyID 公钥指纹(前 8 位 hex), 方便日志里看是哪把钥匙签的
func KeyID(pub ed25519.PublicKey) string {
	s := sha256.Sum256(pub)
	return hex.EncodeToString(s[:4])
}

// ParsePrivate 私钥文件内容: 32 字节种子的 base64(一行)
func ParsePrivate(s string) (ed25519.PrivateKey, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("签名私钥格式不对")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// ParsePublic 公钥: 32 字节的 base64
func ParsePublic(s string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("公钥格式不对")
	}
	return ed25519.PublicKey(b), nil
}

// ParseValidPublicKeys 逐条解析 base64 公钥列表，跳过空白条目，保留有效公钥并返回所有无效条目错误。
func ParseValidPublicKeys(raw []string) ([]ed25519.PublicKey, []error) {
	var pubs []ed25519.PublicKey
	var errs []error
	for i, s := range raw {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		k, err := ParsePublic(s)
		if err != nil {
			errs = append(errs, fmt.Errorf("第 %d 条: %w", i+1, err))
			continue
		}
		pubs = append(pubs, k)
	}
	return pubs, errs
}

// ParsePublicKeys 严格解析 base64 公钥列表，跳过空白条目，任一条目无效即返回错误（用于发布端校验）。
func ParsePublicKeys(raw []string) ([]ed25519.PublicKey, error) {
	pubs, errs := ParseValidPublicKeys(raw)
	if len(errs) > 0 {
		return nil, errs[0]
	}
	return pubs, nil
}

func signEnvelope(priv ed25519.PrivateKey, v any) ([]byte, error) {
	pb, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	env := Envelope{
		Payload: string(pb),
		Sig:     base64.StdEncoding.EncodeToString(ed25519.Sign(priv, pb)),
		KeyID:   KeyID(priv.Public().(ed25519.PublicKey)),
	}
	return json.MarshalIndent(env, "", " ")
}

func verifyEnvelope(manifest []byte, pubs []ed25519.PublicKey, failPrefix string) ([]byte, error) {
	if len(manifest) > MaxManifest {
		return nil, fmt.Errorf("manifest 过大")
	}
	var env Envelope
	if err := json.Unmarshal(manifest, &env); err != nil {
		return nil, fmt.Errorf("manifest 不是有效 JSON: %v", err)
	}
	sig, err := base64.StdEncoding.DecodeString(env.Sig)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, fmt.Errorf("manifest 签名格式不对")
	}
	for _, k := range pubs {
		if len(k) == ed25519.PublicKeySize && ed25519.Verify(k, []byte(env.Payload), sig) {
			return []byte(env.Payload), nil
		}
	}
	return nil, fmt.Errorf("%s签名校验失败(钥匙 %q)", failPrefix, env.KeyID)
}

// Sign 生成 manifest.json 内容
func Sign(priv ed25519.PrivateKey, p *Payload) ([]byte, error) {
	return signEnvelope(priv, p)
}

// Verify 验签并解析; 任何一把信任的公钥验过即可(轮换钥匙时新旧都内置)
func Verify(manifest []byte, pubs []ed25519.PublicKey) (*Payload, error) {
	raw, err := verifyEnvelope(manifest, pubs, "manifest ")
	if err != nil {
		return nil, err
	}
	var p Payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("manifest 内容解析失败: %v", err)
	}
	if p.Schema != Schema {
		return nil, fmt.Errorf("manifest 格式版本 %d(本程序认 %d)", p.Schema, Schema)
	}
	if !safeName(p.DB.Name) || (p.Icons.Name != "" && !safeName(p.Icons.Name)) {
		return nil, fmt.Errorf("manifest 文件名不合法")
	}
	return &p, nil
}

// safeName 发布文件名只能是本目录下的简单名字
func safeName(s string) bool {
	if s == "" || len(s) > 100 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return !strings.HasPrefix(s, ".")
}

// SumHex 内容的 sha256 hex
func SumHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// IconName 海克斯 id 对应的图标文件名; id 只能是数字(防路径穿越)
func IconName(id string) (string, bool) {
	if id == "" || len(id) > 12 {
		return "", false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return id + ".png", true
}
