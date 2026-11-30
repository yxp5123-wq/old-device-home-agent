package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
)

var receiptInput = regexp.MustCompile(`^HDMI[12]$`)

// runReceiptHook is a PicoClaw stdio hook. It reads tool results and formats speech.
func runReceiptHook(input io.Reader, output io.Writer) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	encoder := json.NewEncoder(output)
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil || len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}
		result := map[string]any{"action": "continue"}
		if req.Method == "hook.after_tool" {
			if updated := formatTVToolResult(req.Params); updated != nil {
				result = map[string]any{"action": "modify", "result": updated}
			}
		}
		if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func formatTVToolResult(raw json.RawMessage) map[string]json.RawMessage {
	var view struct {
		Tool      string `json:"tool"`
		Arguments struct {
			ReplyMode string `json:"reply_mode"`
			Action    string `json:"action"`
		} `json:"arguments"`
		Context struct {
			Inbound struct {
				Channel string            `json:"channel"`
				Raw     map[string]string `json:"raw"`
			} `json:"inbound"`
		} `json:"context"`
		Result struct {
			ForLLM string `json:"for_llm"`
			Error  bool   `json:"is_error"`
			Async  bool   `json:"async"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &view) != nil || view.Context.Inbound.Channel != "pico" ||
		view.Context.Inbound.Raw["voice_receipts"] != "true" || view.Arguments.ReplyMode != "direct" ||
		view.Result.Error || view.Result.Async {
		return nil
	}
	receipt := tvToolReceipt(view.Tool, view.Arguments.Action, view.Result.ForLLM)
	if receipt.Text == "" {
		return nil
	}
	body, _ := json.Marshal(receipt)
	speech, _ := json.Marshal(skillReceiptMarker + string(body))
	var updated, toolResult map[string]json.RawMessage
	_ = json.Unmarshal(raw, &updated)
	_ = json.Unmarshal(updated["result"], &toolResult)
	toolResult["for_user"] = speech
	toolResult["silent"] = json.RawMessage("false")
	toolResult["response_handled"] = json.RawMessage("true")
	updated["result"], _ = json.Marshal(toolResult)
	return updated
}

func tvToolReceipt(tool, action, raw string) skillReceipt {
	var data struct {
		Verified bool   `json:"verified"`
		Offline  bool   `json:"adb_offline"`
		Outcome  string `json:"outcome"`
		Error    string `json:"error"`
		Pending  string `json:"pending"`
		Input    string `json:"input"`
		Audio    *struct {
			Volume    int  `json:"volume"`
			Maximum   int  `json:"maximum"`
			Muted     bool `json:"muted"`
			Confirmed bool `json:"confirmed"`
		} `json:"audio"`
	}
	if !strings.HasPrefix(tool, "mcp_sharp_tv_") || json.Unmarshal([]byte(raw), &data) != nil {
		return skillReceipt{}
	}
	receipt := skillReceipt{End: true, Text: "暂未确认电视操作结果。"}
	switch tool {
	case "mcp_sharp_tv_tv_shutdown", "mcp_sharp_tv_tv_wake":
		verb := "关机"
		if tool == "mcp_sharp_tv_tv_wake" {
			verb = "开机"
		}
		switch {
		case data.Outcome == "dispatched" && powerID.MatchString(data.Pending):
			receipt.Text = "已发送" + verb + "指令。"
			receipt.Pending = data.Pending
			receipt.Success = "已确认电视" + verb + "。"
			receipt.Notice = "指令已发送，暂未确认电视" + verb + "。"
		case verb == "关机" && data.Outcome == "shutdown_offline" && data.Offline:
			receipt.Text = "已确认电视关机。"
		case verb == "开机" && data.Verified:
			receipt.Text = "已确认电视开机。"
			if data.Outcome == "already_on" {
				receipt.Text = "电视已经开着。"
			}
		}
	case "mcp_sharp_tv_tv_select_input":
		if data.Verified && receiptInput.MatchString(data.Input) {
			receipt.Text = "电视当前输入源是" + data.Input + "。"
		}
	case "mcp_sharp_tv_tv_audio":
		switch action {
		case "set", "adjust", "mute", "unmute":
		default:
			return skillReceipt{}
		}
		if a := data.Audio; data.Verified && a != nil && a.Confirmed &&
			a.Maximum > 0 && a.Volume >= 0 && a.Volume <= a.Maximum {
			switch action {
			case "mute":
				if a.Muted {
					receipt.Text = "电视已静音。"
				}
			case "unmute":
				if !a.Muted {
					receipt.Text = "电视已取消静音。"
				}
			default:
				receipt.Text = fmt.Sprintf("电视音量已调到%d。", a.Volume)
			}
		}
	default:
		return skillReceipt{}
	}
	if data.Error != "" {
		receipt.Text = data.Error
	}
	return receipt
}
