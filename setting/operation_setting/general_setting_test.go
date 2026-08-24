package operation_setting

import "testing"

func TestGeneralSettingStreamingKeepaliveDefaults(t *testing.T) {
	setting := GetGeneralSetting()
	if !setting.PingIntervalEnabled {
		t.Fatal("streaming keepalive must be enabled by default")
	}
	if setting.PingIntervalSeconds != 30 {
		t.Fatalf("streaming keepalive interval = %d, want 30", setting.PingIntervalSeconds)
	}
}
