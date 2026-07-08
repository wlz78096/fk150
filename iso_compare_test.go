package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestCompareWithOriginal150cn 用 ceshihg13 的原始参数生成 ISO，
// 挂载后与 C:\Windows\150cn\temp\ceshihg13 中的原始文件做字节级对比。
func TestCompareWithOriginal150cn(t *testing.T) {
	isoPath := `D:\vhd\ipiso\test_compare.iso`
	defer os.Remove(isoPath)

	// ceshihg13 的实际参数
	err := buildIpISO(isoPath, "ceshihg13",
		"192.168.198.24", "255.255.255.0", "192.168.198.1",
		"223.5.5.5", "223.6.6.6", "52chikfc",
		`d:\mupan\centos7.6.vhdx`, `d:\vhd\ceshihg13.vhdx`, 40,
		"192.168.198.24$255.255.255.0$192.168.198.1$223.5.5.5$223.6.6.6$NULL$adsl#",
		"071391107427/123321")
	if err != nil {
		t.Fatalf("buildIpISO failed: %v", err)
	}

	origDir := `C:\Windows\150cn\temp\ceshihg13`

	// 挂载新 ISO
	drive := mountISO(t, isoPath)
	defer unmountISO(isoPath)

	// 对比每个文件（原始文件名是小写，ISO 中是大写）
	filePairs := []struct {
		orig string
		iso  string
	}{
		{"set.txt", "SET.TXT"},
		{"ip.bat", "IP.BAT"},
		{"ip.txt", "IP.TXT"},
		{"adsl.bat", "ADSL.BAT"},
		{"adsl.txt", "ADSL.TXT"},
	}

	allMatch := true
	for _, fp := range filePairs {
		origPath := origDir + `\` + fp.orig
		isoPath := drive + `:\` + fp.iso

		origBytes, err := os.ReadFile(origPath)
		if err != nil {
			fmt.Printf("  SKIP: %s (original not found)\n", fp.orig)
			continue
		}
		isoBytes, err := os.ReadFile(isoPath)
		if err != nil {
			t.Errorf("  FAIL: read %s from ISO failed: %v", fp.iso, err)
			continue
		}

		origSize := len(origBytes)
		isoSize := len(isoBytes)

		if origSize != isoSize {
			fmt.Printf("  MISMATCH: %s — original=%d bytes, Go=%d bytes (diff %+d)\n",
				fp.orig, origSize, isoSize, isoSize-origSize)
			// 找第一个不同的字节
			minLen := origSize
			if isoSize < minLen {
				minLen = isoSize
			}
			for i := 0; i < minLen; i++ {
				if origBytes[i] != isoBytes[i] {
					fmt.Printf("    First diff at byte %d: orig=0x%02X('%c') go=0x%02X('%c')\n",
						i, origBytes[i], origBytes[i], isoBytes[i], isoBytes[i])
					break
				}
			}
			allMatch = false
		} else {
			match := true
			for i := 0; i < origSize; i++ {
				if origBytes[i] != isoBytes[i] {
					match = false
					fmt.Printf("  DIFF: %s same size (%d) but byte %d differs: orig=0x%02X go=0x%02X\n",
						fp.orig, origSize, i, origBytes[i], isoBytes[i])
					allMatch = false
					break
				}
			}
			if match {
				fmt.Printf("  MATCH: %s — %d bytes, byte-for-byte identical\n", fp.orig, origSize)
			}
		}
	}

	if allMatch {
		fmt.Println("\n=== ALL FILES MATCH ORIGINAL 150cn ===")
	} else {
		t.Errorf("\nSome files differ from original 150cn")
	}

	// 显示原始 150cn 目录中其他文件（如果有）
	entries, _ := os.ReadDir(origDir)
	fmt.Println("\nOriginal 150cn directory contents:")
	for _, e := range entries {
		info, _ := e.Info()
		fmt.Printf("  %s (%d bytes)\n", e.Name(), info.Size())
	}

	// 显示 ISO 中的文件
	fmt.Println("\nGo ISO contents:")
	psOut, _ := exec.Command("powershell", "-NoProfile", "-Command",
		fmt.Sprintf("Get-ChildItem '%s:\\' | ForEach-Object { $_.Name + ' (' + $_.Length + ' bytes)' }", drive)).Output()
	fmt.Println(strings.TrimSpace(string(psOut)))
}
