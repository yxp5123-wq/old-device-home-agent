package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const tvExtras = "CLASSPATH=/data/local/tmp/zsk-sharp-tv-extras.jar app_process /system/bin TvExtras"

var (
	activityLine = regexp.MustCompile(`\bu0 +([[:alnum:]_.]+)/(\.?[[:alnum:]_.$]+)`)
	packageName  = regexp.MustCompile(`^[[:alnum:]_]+(\.[[:alnum:]_]+)+$`)
	activityName = regexp.MustCompile(`^\.?[[:alnum:]_.$]+$`)
)

type audioArgs struct {
	ReplyMode string `json:"reply_mode,omitempty" jsonschema:"单项明确语音控制用 direct，查询或其他请求省略"`
	Action    string `json:"action" jsonschema:"read 查询；set 设到 value；adjust 按 value 增减；mute 静音；unmute 取消静音"`
	Value     *int   `json:"value,omitempty" jsonschema:"set 用绝对音量；adjust 用有正负号的步数"`
}

type audioState struct {
	Volume    int  `json:"volume"`
	Maximum   int  `json:"maximum"`
	Muted     bool `json:"muted"`
	Confirmed bool `json:"confirmed"`
}

type appArgs struct {
	Action string `json:"action" jsonschema:"find 查找已安装应用；foreground 查询当前前台；open 打开指定应用"`
	App    string `json:"app,omitempty" jsonschema:"find 可填应用名筛选；open 填指定的应用名或包名"`
}

type tvApp struct {
	App      string `json:"app"`
	Package  string `json:"package"`
	Activity string `json:"activity,omitempty"`
}

func audioAction(ctx context.Context, tv television, in audioArgs) result {
	value := 0
	switch in.Action {
	case "read", "mute", "unmute":
		if in.Value != nil {
			return fail("invalid_argument", "这个音量操作无需数值")
		}
	case "set", "adjust":
		if in.Value == nil || *in.Value < -100 || *in.Value > 100 ||
			(in.Action == "set" && *in.Value < 0) {
			return fail("invalid_argument", "请提供有效的音量或音量增减步数")
		}
		value = *in.Value
	default:
		return fail("invalid_argument", "请选择有效的音量操作")
	}
	out, err := tv.shell(ctx, 4200*time.Millisecond,
		tvExtras+" audio "+in.Action+" "+strconv.Itoa(value))
	if strings.Contains(out, "volume outside actual television range") {
		return fail("invalid_argument", "请求的音量超出电视允许范围，先查询音量上限")
	}
	var audio audioState
	if err != nil || json.Unmarshal([]byte(lookup(out, "SHARP_TV_AUDIO")), &audio) != nil {
		return fail("audio_unavailable", "无法读回电视音量和静音状态")
	}
	if !audio.Confirmed {
		return result{Outcome: "not_confirmed", Audio: &audio, Error: "电视回读未确认目标音量或静音状态"}
	}
	return result{Verified: true, Outcome: "audio_readback", Audio: &audio}
}

func foregroundApp(output string) *tvApp {
	for _, key := range []string{"mResumedActivity", "mFocusedActivity"} {
		for _, line := range strings.Split(output, "\n") {
			if !strings.Contains(line, key) {
				continue
			}
			match := activityLine.FindStringSubmatch(line)
			if len(match) == 3 {
				return &tvApp{Package: match[1], Activity: match[2]}
			}
		}
	}
	return nil
}

func activeApp(ctx context.Context, tv television) *tvApp {
	out, err := tv.shell(ctx, 2200*time.Millisecond,
		"dumpsys activity activities | grep -E 'mResumedActivity|mFocusedActivity'")
	if err != nil {
		return nil
	}
	return foregroundApp(out)
}

func listApps(ctx context.Context, tv television, query string) ([]tvApp, error) {
	encoded := "-"
	if query != "" {
		encoded = base64.RawURLEncoding.EncodeToString([]byte(query))
	}
	out, err := tv.shell(ctx, 4200*time.Millisecond, tvExtras+" apps "+encoded)
	if err != nil {
		return nil, err
	}
	var apps []tvApp
	err = json.Unmarshal([]byte(lookup(out, "SHARP_TV_APPS")), &apps)
	return apps, err
}

func appsAction(ctx context.Context, tv television, in appArgs) result {
	if in.Action == "foreground" {
		app := activeApp(ctx, tv)
		if app == nil {
			return fail("app_unavailable", "无法读回电视当前前台应用")
		}
		return result{Verified: true, Outcome: "foreground_read", App: app}
	}
	query := strings.TrimSpace(in.App)
	if in.Action != "find" && in.Action != "open" ||
		(in.Action == "open" && query == "") || len(query) > 120 || !utf8.ValidString(query) {
		return fail("invalid_argument", "请指定要查找或打开的电视应用")
	}
	apps, err := listApps(ctx, tv, query)
	if err != nil {
		return fail("app_unavailable", "未能从电视读到已安装的可打开应用")
	}
	if in.Action == "find" {
		return result{Verified: true, Outcome: "apps_read", Apps: apps}
	}
	if len(apps) == 0 {
		return fail("app_missing", "电视未查到可打开的应用")
	}
	if len(apps) != 1 {
		return result{Outcome: "ambiguous_app", Apps: apps, Error: "查到多个应用，请按应用名或包名区分"}
	}
	wanted := apps[0]
	if !packageName.MatchString(wanted.Package) || !activityName.MatchString(wanted.Activity) {
		return fail("app_unavailable", "电视返回的应用入口不可用")
	}
	if current := activeApp(ctx, tv); current != nil && current.Package == wanted.Package {
		return result{Verified: true, Outcome: "already_foreground", App: &wanted}
	}
	screen := currentScreen(ctx, tv)
	if !screen.Verified || screen.Screen != "ON" {
		return fail("screen_not_on", "暂未确认电视亮屏，应用尚未打开")
	}
	command := "am start -n '" + wanted.Package + "/" + wanted.Activity + "'"
	_, _ = tv.shell(ctx, 2800*time.Millisecond, command)
	for attempt := 0; attempt < 5 && ctx.Err() == nil; attempt++ {
		if current := activeApp(ctx, tv); current != nil && current.Package == wanted.Package {
			return result{Verified: true, Outcome: "app_opened", App: &wanted}
		}
		if !pause(ctx, 400*time.Millisecond) {
			break
		}
	}
	return result{Outcome: "not_confirmed", App: activeApp(ctx, tv), Error: "暂未确认指定应用到了前台"}
}
