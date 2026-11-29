package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const installRoot = "/data/zsk-smart-speaker"
const searchChanges = installRoot + "/voice/search-change-20261125"

func prepareSearchConfigs() error {
	local, err := os.ReadFile(installRoot + "/voice/local.json")
	if err != nil {
		return err
	}
	var settings settings
	if err = json.Unmarshal(local, &settings); err != nil || len(settings.LocalToken) < 32 {
		return errors.New("invalid local settings")
	}
	if err = os.Mkdir(searchChanges, 0700); err != nil {
		return err
	}
	inputs := []struct{ path, name string }{
		{installRoot + "/main/.picoclaw/config.json", "main"},
		{installRoot + "/voice/pico-main-config.json", "activation"},
	}
	for _, in := range inputs {
		raw, err := os.ReadFile(in.path)
		if err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(searchChanges, in.name+".original"), raw, 0600); err != nil {
			return err
		}
		updated, err := addSearchServer(raw, settings.LocalToken)
		if err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(searchChanges, in.name+".candidate"), updated, 0600); err != nil {
			return err
		}
	}
	fmt.Println("SEARCH_CONFIGS_PREPARED")
	return nil
}

func addSearchServer(raw []byte, token string) ([]byte, error) {
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	tools, ok := root["tools"].(map[string]any)
	if !ok {
		return nil, errors.New("missing Pico tool configuration")
	}
	mcp, ok := tools["mcp"].(map[string]any)
	if !ok {
		mcp = map[string]any{}
		tools["mcp"] = mcp
	}
	servers, ok := mcp["servers"].(map[string]any)
	if !ok {
		servers = map[string]any{}
		mcp["servers"] = servers
	}
	if _, exists := servers["deepseek_web"]; exists {
		return nil, errors.New("search server already configured")
	}
	servers["deepseek_web"] = map[string]any{
		"enabled": true, "deferred": false, "type": "http", "url": searchEndpoint,
		"headers": map[string]string{"Authorization": "Bearer " + token},
	}
	mcp["enabled"] = true
	return json.MarshalIndent(root, "", "  ")
}
