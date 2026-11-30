package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const skillReceiptMarker = "__sharp_skill_receipt__ "

var powerID = regexp.MustCompile("^[0-9a-f]{32}$")

type skillReceipt struct {
	Text    string `json:"text"`
	Pending string `json:"pending,omitempty"`
	Notice  string `json:"notice,omitempty"`
	Success string `json:"success,omitempty"`
	End     bool   `json:"end,omitempty"`
}

func parseSkillReceipt(content string) (skillReceipt, bool) {
	body, ok := strings.CutPrefix(content, skillReceiptMarker)
	var receipt skillReceipt
	if !ok || json.Unmarshal([]byte(body), &receipt) != nil || receipt.Text == "" ||
		(receipt.Pending != "" && !powerID.MatchString(receipt.Pending)) {
		return skillReceipt{}, false
	}
	return receipt, true
}

type tvPowerJob struct {
	Done   bool `json:"done"`
	Result struct {
		Verified bool   `json:"verified"`
		Offline  bool   `json:"adb_offline"`
		Error    string `json:"error"`
	} `json:"result"`
}

func (v *voiceServer) waitTVPower(ctx context.Context, pending, alert, success string) string {
	if alert == "" {
		alert = "暂未确认电视操作结果。"
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	return waitTVPowerJob(ctx, &http.Client{Timeout: 2 * time.Second},
		"http://127.0.0.1:18810/power-jobs/"+pending, v.config.LocalToken, alert, success, time.Second)
}

func waitTVPowerJob(ctx context.Context, client *http.Client, url, token, alert, success string, interval time.Duration) string {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return alert
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if resp, err := client.Do(req); err == nil {
			var job tvPowerJob
			decoded := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&job)
			resp.Body.Close()
			if resp.StatusCode == http.StatusNotFound {
				return alert
			}
			if resp.StatusCode == 200 && decoded == nil && job.Done {
				if job.Result.Verified || job.Result.Offline {
					log.Print("SKILL_POWER_CONFIRMED")
					return success
				}
				log.Print("SKILL_POWER_NOT_CONFIRMED")
				if job.Result.Error != "" {
					return job.Result.Error
				}
				return alert
			}
		}
		select {
		case <-ctx.Done():
			return alert
		case <-ticker.C:
		}
	}
}

func finishVoiceTurn(output io.Writer, endListening bool) error {
	if endListening {
		// Android drains audio after the normal completion frame, then returns to wake-word mode.
		if err := sendFrame(output, 5, []byte{0}); err != nil {
			return err
		}
	}
	return sendFrame(output, 2, nil)
}
