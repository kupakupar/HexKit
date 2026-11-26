// app.go — 程序自更新的发布格式: 作者本机用「程序更新专用钥匙」签名(私钥不上服务器), 服务器只放签好的文件。
// 签名内容绑定用途(kind)和平台, 推荐数据的签名(服务器那把钥匙)不能冒充程序更新, 反之亦然。
//
//	<base>/app/manifest.json        信封 {payload, sig, kid}
//	<base>/app/HexKit-<版本>.exe    新版程序
package dbpub

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
)

const (
	AppKind     = "hexkit-app"
	AppPlatform = "windows-amd64"
	MaxAppExe   = 64 << 20
)

// AppPayload 一次程序发布
type AppPayload struct {
	Schema    int    `json:"schema"`
	Kind      string `json:"kind"`     // 必须是 AppKind
	Platform  string `json:"platform"` // 必须是 AppPlatform
	Version   string `json:"version"`  // 点分数字, 和 exe 里的 appVersion 一致(发布端核对过)
	File      string `json:"file"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Published string `json:"published"`
	Notes     string `json:"notes,omitempty"`
}

// SignApp 生成程序更新的 manifest.json
func SignApp(priv ed25519.PrivateKey, p *AppPayload) ([]byte, error) {
	p.Schema, p.Kind, p.Platform = Schema, AppKind, AppPlatform
	pb, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	env := Envelope{Payload: string(pb), Sig: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, pb)),
		KeyID: KeyID(priv.Public().(ed25519.PublicKey))}
	return json.MarshalIndent(env, "", " ")
}

// VerifyApp 验签(只认程序更新专用公钥) + 用途/平台/文件名/大小检查; 只解析签过名的那串字节
func VerifyApp(manifest []byte, pubs []ed25519.PublicKey) (*AppPayload, error) {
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
	ok := false
	for _, k := range pubs {
		if len(k) == ed25519.PublicKeySize && ed25519.Verify(k, []byte(env.Payload), sig) {
			ok = true
			break
		}
	}
	if !ok {
		return nil, fmt.Errorf("程序更新签名校验失败(钥匙 %q)", env.KeyID)
	}
	var p AppPayload
	if err := json.Unmarshal([]byte(env.Payload), &p); err != nil {
		return nil, fmt.Errorf("manifest 内容解析失败: %v", err)
	}
	switch {
	case p.Schema != Schema || p.Kind != AppKind || p.Platform != AppPlatform:
		return nil, fmt.Errorf("不是本平台的程序更新(%d %s %s)", p.Schema, p.Kind, p.Platform)
	case !safeName(p.File) || p.Version == "" || len(p.SHA256) != 64:
		return nil, fmt.Errorf("程序更新 manifest 字段不合法")
	case p.Size <= 0 || p.Size > MaxAppExe:
		return nil, fmt.Errorf("程序大小不合理: %d", p.Size)
	}
	return &p, nil
}
