package main

import "testing"

func TestShutdownDispatchFailure(t *testing.T) {
	cases := []struct {
		output string
		want   string
	}{
		{"error: device offline", "shutdown_dispatch_unconfirmed"},
		{"SHARP_TV_SHUTDOWN_DISPATCH\r\nerror: closed", ""},
		{"SHARP_TV_SHUTDOWN_DISPATCH\njava.lang.SecurityException", "shutdown_rejected"},
		{"SHARP_TV_SHUTDOWN_DISPATCH\nFailed to shutdown", "shutdown_rejected"},
		{"prefix SHARP_TV_SHUTDOWN_DISPATCH", "shutdown_dispatch_unconfirmed"},
	}
	for _, c := range cases {
		if reply := shutdownDispatchFailure(c.output); reply.Outcome != c.want || reply.Verified || reply.ADBOffline {
			t.Errorf("output %q gave %+v, want outcome %q with no confirmation", c.output, reply, c.want)
		}
	}
}
