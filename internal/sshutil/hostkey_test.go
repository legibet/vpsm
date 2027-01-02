package sshutil

import (
	"slices"
	"testing"
)

func TestParseResolvedSSHConfigKnownHostsPaths(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		output    string
		wantFiles []string
	}{
		{
			name: "single unquoted unix path with spaces",
			output: "hostname 203.0.113.10\n" +
				"port 22\n" +
				"userknownhostsfile /Users/Jane Doe/.ssh/known_hosts\n" +
				"globalknownhostsfile none\n",
			wantFiles: []string{"/Users/Jane Doe/.ssh/known_hosts"},
		},
		{
			name: "multiple unquoted unix paths with spaces",
			output: "hostname 203.0.113.10\n" +
				"port 22\n" +
				"userknownhostsfile /Users/Jane Doe/.ssh/known_hosts /Users/Jane  Doe/.ssh/known_hosts2\n" +
				"globalknownhostsfile /etc/ssh/my known_hosts /etc/ssh/my known_hosts2\n",
			wantFiles: []string{
				"/Users/Jane Doe/.ssh/known_hosts",
				"/Users/Jane  Doe/.ssh/known_hosts2",
				"/etc/ssh/my known_hosts",
				"/etc/ssh/my known_hosts2",
			},
		},
		{
			name: "windows drive and unc paths with spaces and crlf",
			output: "hostname 203.0.113.10\r\n" +
				"port 2222\r\n" +
				"stricthostkeychecking yes\r\n" +
				"userknownhostsfile C:\\Users\\Jane Doe\\.ssh\\known_hosts D:/My Keys/known_hosts2\r\n" +
				"globalknownhostsfile \\\\fileserver\\ssh share\\known_hosts \\\\fileserver\\ssh share\\known_hosts2\r\n",
			wantFiles: []string{
				`C:\Users\Jane Doe\.ssh\known_hosts`,
				"D:/My Keys/known_hosts2",
				`\\fileserver\ssh share\known_hosts`,
				`\\fileserver\ssh share\known_hosts2`,
			},
		},
		{
			name: "double quoted and mixed paths",
			output: "hostname 203.0.113.10\n" +
				"port 22\n" +
				"userknownhostsfile \"/Users/Jane Doe/.ssh/known_hosts\" /Users/Jane Doe/.ssh/known_hosts2\n" +
				"globalknownhostsfile /etc/ssh/my known_hosts \"/etc/ssh/other /dir/known_hosts2\"\n",
			wantFiles: []string{
				"/Users/Jane Doe/.ssh/known_hosts",
				"/Users/Jane Doe/.ssh/known_hosts2",
				"/etc/ssh/my known_hosts",
				"/etc/ssh/other /dir/known_hosts2",
			},
		},
		{
			name: "none values unquoted and quoted",
			output: "hostname 203.0.113.10\n" +
				"port 22\n" +
				"userknownhostsfile none\n" +
				"globalknownhostsfile \"none\"\n",
			wantFiles: []string{},
		},
		{
			name: "single unquoted relative path with spaces",
			output: "hostname 203.0.113.10\n" +
				"port 22\n" +
				"userknownhostsfile my ssh dir/known_hosts\n",
			wantFiles: []string{"my ssh dir/known_hosts"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := parseResolvedSSHConfig(tt.output)
			if err != nil {
				t.Fatalf("parse resolved ssh config: %v", err)
			}
			if !slices.Equal(cfg.KnownHostsFiles, tt.wantFiles) {
				t.Fatalf("KnownHostsFiles = %#v, want %#v", cfg.KnownHostsFiles, tt.wantFiles)
			}
		})
	}
}

func TestParseKnownHostsFilesTildePrefixes(t *testing.T) {
	t.Parallel()

	got := parseKnownHostsFiles(`~/My Docs/.ssh/known_hosts ~\My Docs\.ssh\known_hosts2`)
	want := []string{
		`~/My Docs/.ssh/known_hosts`,
		`~\My Docs\.ssh\known_hosts2`,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("parseKnownHostsFiles() = %#v, want %#v", got, want)
	}
}
