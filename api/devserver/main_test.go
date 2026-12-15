package main

import (
	"os"
	"testing"
)

func TestEnvOr(t *testing.T) {
	t.Setenv("WB_DEV_TEST", " value ")
	if got := envOr("WB_DEV_TEST", "def"); got != "value" {
		t.Errorf("envOr 应 TrimSpace 后返回，得到 %q", got)
	}
	os.Unsetenv("WB_DEV_TEST")
	if got := envOr("WB_DEV_TEST", "def"); got != "def" {
		t.Errorf("envOr 无值时应返回默认值，得到 %q", got)
	}
	t.Setenv("WB_DEV_TEST", "  ")
	if got := envOr("WB_DEV_TEST", "def"); got != "def" {
		t.Errorf("envOr 全空格应返回默认值，得到 %q", got)
	}
}
