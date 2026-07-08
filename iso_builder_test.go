package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestCleanExtraAry(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{
			"192.168.1.100$255.255.255.0$192.168.1.1$223.5.5.5$223.6.6.6$NULL$adsl#",
			"192.168.1.100$255.255.255.0$192.168.1.1$223.5.5.5$223.6.6.6$$adsl#",
		},
		{
			"192.168.1.100$255.255.255.0$192.168.1.1$223.5.5.5$223.6.6.6$$adsl#",
			"192.168.1.100$255.255.255.0$192.168.1.1$223.5.5.5$223.6.6.6$$adsl#",
		},
		{"", ""},
		{"NULL", ""},
		{"null", ""},
		{"None", ""},
		{"abc$NULL$def", "abc$$def"},
		{"a$null$b$None$c", "a$$b$$c"},
	}

	for i, tc := range tests {
		result := cleanExtraAry(tc.input)
		if result != tc.expected {
			t.Errorf("test %d: cleanExtraAry(%q) = %q, want %q", i, tc.input, result, tc.expected)
		} else {
			fmt.Printf("  OK: cleanExtraAry(%q) = %q\n", tc.input, result)
		}
	}
}

func TestParseAdslInfo_Null(t *testing.T) {
	tests := []struct {
		input      string
		expectUser string
		expectPass string
	}{
		{"NULL", "", ""},
		{"null", "", ""},
		{"None", "", ""},
		{"", "", ""},
		{"user/pass", "user", "pass"},
	}

	for i, tc := range tests {
		// 模拟 buildIpISO 中的 NULL 清理
		input := tc.input
		if strings.EqualFold(strings.TrimSpace(input), "null") || strings.EqualFold(strings.TrimSpace(input), "none") {
			input = ""
		}
		user, pass := parseAdslInfo(input)
		if user != tc.expectUser || pass != tc.expectPass {
			t.Errorf("test %d: parseAdslInfo(cleanNull(%q)) = (%q, %q), want (%q, %q)",
				i, tc.input, user, pass, tc.expectUser, tc.expectPass)
		} else {
			fmt.Printf("  OK: parseAdslInfo(cleanNull(%q)) = (%q, %q)\n", tc.input, user, pass)
		}
	}
}

func TestBuildIpISO_NullIntegration(t *testing.T) {
	isoPath := `D:\vhd\ipiso\test_null_fix.iso`
	defer os.Remove(isoPath)

	// 模拟 ceshihg13 参数（含 NULL 的 iparycon）
	err := buildIpISO(isoPath, "ceshihg13",
		"192.168.198.24", "255.255.255.0", "192.168.198.1",
		"223.5.5.5", "223.6.6.6", "52chikfc",
		`d:\mupan\centos7.6.vhdx`, `d:\vhd\ceshihg13.vhdx`, 40,
		"192.168.198.24$255.255.255.0$192.168.198.1$223.5.5.5$223.6.6.6$NULL$adsl#",
		"071391107427/123321")

	if err != nil {
		t.Fatalf("buildIpISO failed: %v", err)
	}
	fmt.Printf("  OK: ISO built at %s (%d bytes)\n", isoPath, fileSize(isoPath))

	// 挂载 ISO 并验证所有文件
	drive := mountISO(t, isoPath)
	defer unmountISO(isoPath)

	// 验证各文件大小与原始 150cn 完全一致
	expectedSizes := map[string]int{
		"SET.TXT":  186,
		"IP.BAT":   298,
		"IP.TXT":   85,
		"ADSL.BAT": 37,
		"ADSL.TXT": 19,
	}
	for name, expected := range expectedSizes {
		filePath := drive + `:\` + name
		info, err := os.Stat(filePath)
		if err != nil {
			t.Fatalf("stat %s failed: %v", name, err)
		}
		actual := int(info.Size())
		if actual != expected {
			content, _ := os.ReadFile(filePath)
			t.Errorf("  FAIL: %s size = %d, want %d (diff %d)\n  content: %q",
				name, actual, expected, actual-expected, string(content))
		} else {
			fmt.Printf("  OK: %s = %d bytes\n", name, actual)
		}
	}

	// 验证 SET.TXT 无 NULL 且末尾无换行
	setTxt, _ := os.ReadFile(drive + `:\SET.TXT`)
	if strings.Contains(string(setTxt), "NULL") {
		t.Errorf("SET.TXT still contains NULL!")
	}
	if len(setTxt) > 0 && (setTxt[len(setTxt)-1] == '\n' || setTxt[len(setTxt)-1] == '\r') {
		t.Errorf("SET.TXT has trailing newline! Last bytes: %x", setTxt[len(setTxt)-3:])
	}
}

// mountISO 挂载 ISO 并返回盘符
func mountISO(t *testing.T, isoPath string) string {
	t.Helper()
	cmd := fmt.Sprintf(`Mount-DiskImage -ImagePath '%s' -PassThru | Get-Volume | Select-Object -ExpandProperty DriveLetter`, isoPath)
	out, err := exec.Command("powershell", "-NoProfile", "-Command", cmd).Output()
	if err != nil {
		t.Fatalf("mount ISO failed: %v", err)
	}
	return strings.TrimSpace(string(out))
}

func unmountISO(isoPath string) {
	exec.Command("powershell", "-NoProfile", "-Command",
		fmt.Sprintf("Dismount-DiskImage -ImagePath '%s'", isoPath)).Run()
}

// readISOFile 挂载 ISO 并读取指定文件内容
func readISOFile(t *testing.T, isoPath, fileName string) string {
	t.Helper()
	drive := mountISO(t, isoPath)
	defer unmountISO(isoPath)

	filePath := drive + `:\` + fileName
	content, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("read %s failed: %v", filePath, err)
	}
	return string(content)
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}
