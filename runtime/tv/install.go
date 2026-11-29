package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const picoConfig = "/data/zsk-smart-speaker/main/.picoclaw/config.json"

type object map[string]json.RawMessage

func nested(parent object, name string) (object, error) {
	next := make(object)
	if data, ok := parent[name]; ok {
		if err := json.Unmarshal(data, &next); err != nil {
			return nil, err
		}
		if next == nil {
			return nil, errors.New("incorrect PicoClaw configuration layout")
		}
	}
	return next, nil
}

func register() error {
	auth, err := authorization()
	if err != nil {
		return err
	}
	info, err := os.Lstat(picoConfig)
	if err != nil {
		return err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || owner.Uid != 9999 || info.Mode().Perm() != 0600 {
		return errors.New("unexpected PicoClaw configuration ownership or mode")
	}
	raw, err := os.ReadFile(picoConfig)
	if err != nil {
		return err
	}
	var config object
	if err = json.Unmarshal(raw, &config); err != nil {
		return err
	}
	tools, err := nested(config, "tools")
	if err != nil {
		return err
	}
	options, err := nested(tools, "mcp")
	if err != nil {
		return err
	}
	servers, err := nested(options, "servers")
	if err != nil {
		return err
	}
	entry, err := json.Marshal(map[string]any{
		"enabled": true, "deferred": false, "type": "http",
		"url":     "http://" + mcpAddress + "/mcp",
		"headers": map[string]string{"Authorization": auth},
	})
	if err != nil {
		return err
	}
	if existing, found := servers["sharp_tv"]; found {
		var actual, expected any
		_ = json.Unmarshal(existing, &actual)
		_ = json.Unmarshal(entry, &expected)
		a, _ := json.Marshal(actual)
		b, _ := json.Marshal(expected)
		if string(a) == string(b) {
			return nil
		}
		return errors.New("an incompatible sharp_tv registration already exists")
	}
	servers["sharp_tv"] = entry
	options["servers"], err = json.Marshal(servers)
	if err != nil {
		return err
	}
	tools["mcp"], err = json.Marshal(options)
	if err != nil {
		return err
	}
	config["tools"], err = json.Marshal(tools)
	if err != nil {
		return err
	}
	rendered, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}

	backup, err := os.OpenFile(filepath.Join(base, "config.before-tv.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	switch {
	case errors.Is(err, os.ErrExist):
		prior, err := readPrivate(filepath.Join(base, "config.before-tv.json"))
		if err != nil || !bytes.Equal(prior, raw) {
			return errors.New("PicoClaw config changed since backup")
		}
	case err != nil:
		return err
	default:
		_, writeErr := backup.Write(raw)
		if err := errors.Join(writeErr, backup.Close()); err != nil {
			return err
		}
	}
	temp, err := os.CreateTemp(filepath.Dir(picoConfig), ".sharp-tv-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.Write(append(rendered, '\n')); err == nil {
		err = temp.Chown(int(owner.Uid), int(owner.Gid))
	}
	if err = errors.Join(err, temp.Close()); err != nil {
		return err
	}
	current, err := os.ReadFile(picoConfig)
	if err != nil || !bytes.Equal(current, raw) {
		return errors.New("PicoClaw config changed during setup")
	}
	return os.Rename(temp.Name(), picoConfig)
}

type authenticatedClient struct{ auth string }

func (client authenticatedClient) RoundTrip(request *http.Request) (*http.Response, error) {
	r := request.Clone(request.Context())
	r.Header.Set("Authorization", client.auth)
	return http.DefaultTransport.RoundTrip(r)
}

func check() error {
	auth, err := authorization()
	if err != nil {
		return err
	}
	local := &http.Client{Timeout: 3 * time.Second}
	response, err := local.Get("http://" + mcpAddress + "/mcp")
	if err != nil {
		return err
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		return errors.New("TV tool endpoint did not reject unauthenticated request")
	}
	fmt.Println("unauthenticated", response.StatusCode)
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "sharp-tv-check", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   "http://" + mcpAddress + "/mcp",
		HTTPClient: &http.Client{Transport: authenticatedClient{auth: auth}},
	}, nil)
	if err != nil {
		return err
	}
	defer session.Close()
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		return err
	}
	expected := map[string]bool{"tv_status": true, "tv_get_input": true, "tv_select_input": true, "tv_shutdown": true, "tv_wake": true,
		"tv_audio": true, "tv_apps": true}
	for _, tool := range list.Tools {
		if !expected[tool.Name] {
			return fmt.Errorf("unexpected TV tool %s", tool.Name)
		}
		delete(expected, tool.Name)
		fmt.Println("tool", tool.Name)
	}
	if len(expected) != 0 {
		return errors.New("expected TV tools are missing")
	}
	screenOn := false
	probes := []mcp.CallToolParams{
		{Name: "tv_status", Arguments: map[string]any{}},
		{Name: "tv_get_input", Arguments: map[string]any{}},
		{Name: "tv_audio", Arguments: map[string]any{"action": "read"}},
		{Name: "tv_apps", Arguments: map[string]any{"action": "foreground"}},
	}
	for _, probe := range probes {
		name := probe.Name
		res, err := session.CallTool(ctx, &probe)
		if err != nil {
			return err
		}
		data, err := json.Marshal(res.StructuredContent)
		if err != nil {
			return err
		}
		fmt.Println(name, string(data))
		var checked result
		if res.IsError || json.Unmarshal(data, &checked) != nil || !checked.Verified {
			return fmt.Errorf("%s was not verified", name)
		}
		if name == "tv_status" {
			screenOn = checked.Screen == "ON"
		}
	}
	if !screenOn {
		return errors.New("TV is not visibly on for the already-on verification")
	}
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "tv_wake", Arguments: map[string]any{}})
	if err != nil {
		return err
	}
	data, err := json.Marshal(res.StructuredContent)
	if err != nil {
		return err
	}
	fmt.Println("tv_wake", string(data))
	var checked result
	if res.IsError || json.Unmarshal(data, &checked) != nil || checked.Outcome != "already_on" || !checked.Verified {
		return errors.New("TV already-on handling was not verified")
	}
	return nil
}
