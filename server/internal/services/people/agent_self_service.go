package people

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/appcontract"
)

const (
	agentDisplayNamePath = "/api/agent-actions/people/display-name"
	agentDefaultAvatar   = "/api/agent-actions/people/avatar"
	defaultAvatarSize    = 256
)

type defaultAvatarPreset struct {
	ID    string
	Label string
	From  color.NRGBA
	To    color.NRGBA
}

var defaultAvatarPresets = []defaultAvatarPreset{
	{ID: "ocean", Label: "海蓝", From: rgb(0x1E, 0x3A, 0x8A), To: rgb(0x38, 0xBD, 0xF8)},
	{ID: "forest", Label: "森绿", From: rgb(0x14, 0x53, 0x2D), To: rgb(0x4A, 0xDE, 0x80)},
	{ID: "sunset", Label: "落日橙", From: rgb(0x9A, 0x34, 0x12), To: rgb(0xFD, 0xBA, 0x74)},
	{ID: "sakura", Label: "樱粉", From: rgb(0x9D, 0x17, 0x4D), To: rgb(0xF9, 0xA8, 0xD4)},
	{ID: "violet", Label: "暮紫", From: rgb(0x4C, 0x1D, 0x95), To: rgb(0xC4, 0xB5, 0xFD)},
	{ID: "teal", Label: "青碧", From: rgb(0x13, 0x4E, 0x4A), To: rgb(0x5E, 0xEA, 0xD4)},
	{ID: "amber", Label: "琥珀", From: rgb(0x92, 0x40, 0x0E), To: rgb(0xFC, 0xD3, 0x4D)},
	{ID: "graphite", Label: "石墨灰", From: rgb(0x1F, 0x29, 0x37), To: rgb(0x9C, 0xA3, 0xAF)},
}

func rgb(r, g, b uint8) color.NRGBA { return color.NRGBA{R: r, G: g, B: b, A: 0xFF} }

func defaultAvatarPresetByID(id string) (defaultAvatarPreset, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	for _, preset := range defaultAvatarPresets {

		if preset.ID == id || preset.Label == id {
			return preset, true
		}
	}
	return defaultAvatarPreset{}, false
}

func defaultAvatarChoices() string {
	parts := make([]string, 0, len(defaultAvatarPresets))
	for _, preset := range defaultAvatarPresets {
		parts = append(parts, preset.Label)
	}
	return strings.Join(parts, "、")
}

func renderDefaultAvatar(preset defaultAvatarPreset) ([]byte, error) {
	const size = defaultAvatarSize
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	type disc struct{ cx, cy, r, alpha float64 }
	discs := []disc{
		{cx: 0.74, cy: 0.80, r: 0.44, alpha: 0.20},
		{cx: 0.24, cy: 0.22, r: 0.16, alpha: 0.16},
	}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			fx, fy := (float64(x)+0.5)/size, (float64(y)+0.5)/size
			t := (fx + fy) / 2
			r := lerp(float64(preset.From.R), float64(preset.To.R), t)
			g := lerp(float64(preset.From.G), float64(preset.To.G), t)
			b := lerp(float64(preset.From.B), float64(preset.To.B), t)
			for _, d := range discs {
				dist := math.Hypot(fx-d.cx, fy-d.cy)

				coverage := math.Max(0, math.Min(1, (d.r-dist)*size+0.5))
				a := d.alpha * coverage
				r, g, b = lerp(r, 255, a), lerp(g, 255, a), lerp(b, 255, a)
			}
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(math.Round(r)), G: uint8(math.Round(g)), B: uint8(math.Round(b)), A: 0xFF})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func lerp(a, b, t float64) float64 { return a + (b-a)*t }

func decodeAgentJSONBody(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	var body map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求体不是合法 JSON"})
		return nil, false
	}
	return body, true
}

func (s *Service) handleAgentSetDisplayName(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	identity, ok := s.signedSessionIdentity(w, r)
	if !ok {
		return
	}
	body, ok := decodeAgentJSONBody(w, r)
	if !ok {
		return
	}
	username := normalizeUsername(identity.Username)
	previous := ""
	if record, found, err := s.store.Get(r.Context(), username); err == nil && found {
		previous = record.stringValue("display_name")
	}
	resp, failure := s.updateOwnDisplayName(r.Context(), username, stringFromAny(body["display_name"]))
	if failure != nil {
		status := http.StatusBadRequest
		switch failure.kind {
		case displayNameEmployeeMissing:
			status = http.StatusNotFound
		case displayNameStoreFailed:
			status = http.StatusInternalServerError
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": failure.message})
		return
	}
	out := map[string]any{
		"ok":                    true,
		"username":              username,
		"display_name":          resp["display_name"],
		"previous_display_name": previous,
		"chat_name_synced":      false,
	}
	if sync, _ := resp["mm_sync"].(map[string]any); sync != nil {
		out["chat_name_sync"] = sync["status"]
		out["chat_name_synced"] = sync["status"] == "ok"
	}
	out["note"] = "chat_name_synced=false 时聊天里的名字可能要稍后才更新，JClaw 名册里已经改好。"
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) handleAgentSetDefaultAvatar(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	identity, ok := s.signedSessionIdentity(w, r)
	if !ok {
		return
	}
	body, ok := decodeAgentJSONBody(w, r)
	if !ok {
		return
	}
	preset, found := defaultAvatarPresetByID(stringFromAny(body["avatar"]))
	if !found {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "没有这个默认头像，可选：" + defaultAvatarChoices()})
		return
	}
	imageBytes, err := renderDefaultAvatar(preset)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "默认头像生成失败，请稍后再试"})
		return
	}
	username := avatarSafeUsername(identity.Username)
	version, failure := s.storeOwnAvatar(r.Context(), username, "png", imageBytes)
	if failure != nil {
		status, message := http.StatusInternalServerError, "头像暂时保存不了，请稍后再试"
		switch {
		case failure.missing:
			status, message = http.StatusNotFound, "员工名册里还没有你的档案，请联系管理员同步后再换头像"
		case failure.status == http.StatusOK:
			status, message = http.StatusBadRequest, failure.message
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": message})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"avatar":  preset.ID,
		"label":   preset.Label,
		"version": version,
		"url":     "/api/me/avatar?user=" + username + "&v=" + stringFromAny(version),
		"note":    "已换成默认头像「" + preset.Label + "」。想用自己的照片，到 App「我的」页点头像上传。",
	})
}

type setMyDisplayNameInput struct {
	DisplayName string `json:"display_name" jsonschema:"新显示名。2 到 80 个字，同事在通讯录和聊天里看到的名字" jclaw:"minLength=2,maxLength=80"`
}

type setMyDefaultAvatarInput struct {
	Avatar string `json:"avatar" jsonschema:"默认头像。填中文款式名：海蓝、森绿、落日橙、樱粉、暮紫、青碧、琥珀、石墨灰" jclaw:"enum=海蓝|森绿|落日橙|樱粉|暮紫|青碧|琥珀|石墨灰"`
}

func peopleSelfAction(id, path, summary, description, semantic string) appcontract.Operation {
	return appcontract.Operation{
		ID: id, Method: http.MethodPost, Path: path, Summary: summary, Description: description,
		RequiredPermission: "auth.session", Idempotent: true, VoiceEnabled: false, ChatEnabled: true,
		TimeoutMS: 10000,
		Capability: appcontract.Capability{
			Kind: "command", Domain: "people", RiskLevel: "low", ConfirmationPolicy: "always",
			SemanticSummary: semantic, SkillID: "my-profile", SkillPriority: 110,
		},
		Action: &appcontract.Action{
			RiskLevel: "low", ConfirmationPolicy: "always", IdempotencyMode: "required", RetryLimit: 0,
			ExpiresAfterSeconds: 600, Invalidates: []string{"people"},
		},
		ResponseDescription: summary + "结果",
	}
}

func registerPeopleSelfServiceOperations(catalog *appcontract.Catalog) {
	catalog.MustAddSkill(appcontract.Skill{
		ID: "my-profile", Name: "我的资料", Domain: "people", Version: 1,
		Description:  "修改当前用户本人的显示名，或把本人头像换成默认头像库里的一款。",
		Instructions: "只能改当前登录用户本人，不能替同事改名或换头像。新名字没说清楚先追问，不要自己编；头像只能从默认头像库里选，用户想用自己的照片时告诉他到 App「我的」页点头像上传。提交前必须展示表单等待用户确认。",
		Aliases:      []string{"改名字", "改显示名", "改昵称", "换头像", "默认头像", "我的资料"},
		Examples:     []string{"把我的显示名改成张伟", "帮我把名字改成 Zhang Wei", "把我的头像换成海蓝那款默认头像", "给我换个默认头像"},
		AntiExamples: []string{"把张三的名字改一下", "上传这张照片当头像", "改我的登录密码", "我的账号是什么", "查看张三的头像"},
	})

	displayName := peopleSelfAction(
		"set_my_display_name", agentDisplayNamePath, "修改我的显示名",
		"把当前登录用户本人的显示名改成新名字（与 App「我的」页改名同一套逻辑），JClaw 名册立即生效，并同步到聊天里同事看到的名字。只能改本人；新名字 2 到 80 个字，用户没说清楚新名字时先追问，不要猜。",
		"修改当前用户本人在通讯录和聊天里显示的名字。",
	)
	displayName.Impact = "同事在通讯录、任务和聊天（私聊、群、@）里看到的你的名字都会变成新名字"
	displayName.Capability.Aliases = []string{"改名字", "改显示名", "改昵称", "改我的名字", "显示名称"}
	displayName.Capability.Examples = []string{"把我的显示名改成张伟", "帮我把名字改成 Zhang Wei", "我想把昵称改成小王", "我的名字写错了，改成李明"}
	displayName.Capability.AntiExamples = []string{"把张三的名字改成张三丰", "改我的账号", "改登录密码", "我现在叫什么名字", "给群改名"}
	appcontract.MustRegister[setMyDisplayNameInput, map[string]any](catalog, displayName)

	avatar := peopleSelfAction(
		"set_my_default_avatar", agentDefaultAvatar, "换成默认头像",
		"把当前登录用户本人的头像换成默认头像库里的一款（"+defaultAvatarChoices()+"）。对话里不能上传照片：用户想用自己的照片时，告诉他到 App「我的」页点头像上传，不要调用本工具。用户没指定款式时先列出可选款式让他挑，或在表单里给出建议。只能改本人。",
		"把当前用户本人的头像换成默认头像库里的一款。",
	)
	avatar.Impact = "你现在的头像会被替换（包括自己上传的照片，替换后原照片不保留），同事在 JClaw 里会看到新头像"
	avatar.Capability.Aliases = []string{"换头像", "默认头像", "换个头像", "头像换成"}
	avatar.Capability.Examples = []string{"把我的头像换成海蓝那款默认头像", "给我换个默认头像", "头像换成绿色的", "我不想用现在的头像了，换个默认的"}
	avatar.Capability.AntiExamples = []string{"上传这张照片当头像", "把张三的头像换掉", "删除我的头像", "看看我的头像"}
	appcontract.MustRegister[setMyDefaultAvatarInput, map[string]any](catalog, avatar)
}
