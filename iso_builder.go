package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"time"
)

// ISO9660 builder for ip.iso - replicates 150cn format
// Contains: IP.BAT, IP.TXT, SET.TXT, ADSL.BAT, ADSL.TXT, VPS.EXE

const (
	sectorSize = 2048
	volumeID   = "SYS.150CN.COM"
)

type isoFile struct {
	name    string
	content []byte
}

func parseAdslInfo(adslinfo string) (adslUser, adslPass string) {
	if adslinfo == "" {
		return "", ""
	}
	info := strings.TrimSpace(adslinfo)
	// 多个ADSL用空格分隔，取第一个
	if idx := strings.Index(info, " "); idx >= 0 {
		info = info[:idx]
	}
	if idx := strings.Index(info, "/"); idx >= 0 {
		return info[:idx], info[idx+1:]
	}
	return info, ""
}

// cleanExtraAry 清理 extraAry（iparycon）字符串中的 "NULL" 占位符。
// 主控面板的 iparycon 格式为 "$" 分隔的字段，例如：
//   "192.168.1.1$255.255.255.0$192.168.1.1$223.5.5.5$223.6.6.6$NULL$adsl#"
// 其中 "NULL" 是 ASP/SQL Server 在字段为空时的字面量，需要替换为空字符串。
// 注意：不替换 "NOADSL"、"HAVEADSL" 等有效关键字。
func cleanExtraAry(s string) string {
	if s == "" {
		return s
	}
	fields := strings.Split(s, "$")
	for i, f := range fields {
		trimmed := strings.TrimSpace(f)
		lower := strings.ToLower(trimmed)
		if lower == "null" || lower == "none" || lower == "<nil>" {
			fields[i] = ""
		}
	}
	return strings.Join(fields, "$")
}

func buildIpISO(isoPath, vpsname, ip, mask, gateway, dns1, dns2, password, templatePath, vhdPath string, maxspace int, extraAry, adslinfo string) error {
	// 清理所有参数的 "NULL" 占位符（主控 ASP/SQL Server 在字段为空时发送 "NULL"）
	cleanNull := func(s string) string {
		if strings.EqualFold(strings.TrimSpace(s), "null") || strings.EqualFold(strings.TrimSpace(s), "none") {
			return ""
		}
		return s
	}
	ip = cleanNull(ip)
	mask = cleanNull(mask)
	gateway = cleanNull(gateway)
	dns1 = cleanNull(dns1)
	dns2 = cleanNull(dns2)
	password = cleanNull(password)
	adslinfo = cleanNull(adslinfo)
	extraAry = cleanExtraAry(cleanNull(extraAry))

	// 解析 ADSL 信息
	adslUser, adslPass := parseAdslInfo(adslinfo)

	// Build IP.TXT (pipe-separated, 13 fields)
	ipTxtFields := []string{ip, mask, gateway, dns1, dns2, password, "0", "0", "0", "0", "0", "0", "0"}
	for i, f := range ipTxtFields {
		if f == "" {
			ipTxtFields[i] = "0"
		}
	}
	ipTxt := strings.Join(ipTxtFields, "|")

	// Build IP.BAT
	if extraAry == "" {
		extraAry = fmt.Sprintf("%s$%s$%s$%s$%s$%s$#", ip, mask, gateway, dns1, dns2, "")
	}
	// ADSL 标志
	adslFlag := "NOADSL-"
	if adslUser != "" {
		adslFlag = fmt.Sprintf("HAVEADSL-%s/%s", adslUser, adslPass)
	}
	ipBat := fmt.Sprintf("150cnServer.exe installos %s %s %s %s %s %s %s %s %s 1 %d %s 0 0 0 0 0 0 0 NotCluster %s 0 0 []%s",
		vpsname, vpsname, templatePath, vhdPath,
		ip, mask, gateway, dns1, dns2,
		maxspace, password, adslFlag, extraAry)

	// Build SET.TXT
	adslSection := ""
	if adslUser != "" {
		adslSection = fmt.Sprintf("[adsl]%s/%s[/adsl]", adslUser, adslPass)
	} else {
		adslSection = "[adsl][/adsl]"
	}
	setTxt := fmt.Sprintf("[installos]\r\n[vpsname]%s[/vpsname]\r\n[pass]%s[/pass]\r\n%s\r\n[port][/port]\r\n[]%s",
		vpsname, password, adslSection, extraAry)

	// Build ADSL.BAT
	adslBat := ""
	if adslUser != "" {
		adslBat = fmt.Sprintf("Rasdial.exe PPPOE %s %s", adslUser, adslPass)
	} else {
		adslBat = "Rasdial.exe PPPOE  "
	}

	// Build ADSL.TXT
	adslTxt := ""
	if adslUser != "" {
		adslTxt = fmt.Sprintf("%s/%s", adslUser, adslPass)
	}

	// All content is ASCII, no GBK conversion needed
	files := []isoFile{
		{name: "IP.BAT", content: []byte(ipBat)},
		{name: "IP.TXT", content: []byte(ipTxt)},
		{name: "SET.TXT", content: []byte(setTxt)},
		{name: "ADSL.BAT", content: []byte(adslBat)},
		{name: "ADSL.TXT", content: []byte(adslTxt)},
	}

	// Try to include VPS.EXE
	vpsExePath := `C:\Windows\150cnServer\vps.exe`
	if vpsData, err := os.ReadFile(vpsExePath); err == nil {
		files = append(files, isoFile{name: "VPS.EXE", content: vpsData})
	}

	// Build ISO9660
	return writeISO9660(isoPath, files)
}

func writeISO9660(isoPath string, files []isoFile) error {
	numFiles := len(files)
	dirSector := 20

	// Calculate directory size
	dirSize := 68 // "." (34) + ".." (34)
	for _, f := range files {
		isoName := toISO9660Name(f.name)
		entrySize := 33 + len(isoName)
		if entrySize%2 != 0 {
			entrySize++
		}
		dirSize += entrySize
	}
	totalDirSectors := (dirSize + sectorSize - 1) / sectorSize
	fileDataStart := dirSector + totalDirSectors

	// Calculate file sector locations
	fileSectors := make([]int, numFiles)
	currentSector := fileDataStart
	for i, f := range files {
		fileSectors[i] = currentSector
		fileSectorsForContent := (len(f.content) + sectorSize - 1) / sectorSize
		currentSector += fileSectorsForContent
	}
	totalSectors := currentSector

	// Build ISO data
	data := make([]byte, totalSectors*sectorSize)

	// Primary Volume Descriptor (sector 16)
	writePVD(data, 16*sectorSize, totalSectors)

	// Boot Record terminator (sector 17)
	data[17*sectorSize] = 255
	copy(data[17*sectorSize+1:], "CD001")
	data[17*sectorSize+6] = 1

	// Root directory records
	dirOffset := dirSector * sectorSize
	writeDirEntry(data, dirOffset, dirSector, totalDirSectors*sectorSize, true, "\x00")    // "." = 0x00
	writeDirEntry(data, dirOffset+34, dirSector, totalDirSectors*sectorSize, true, "\x01") // ".." = 0x01

	// File entries
	entryOff := dirOffset + 68
	for i, f := range files {
		isoName := toISO9660Name(f.name)
		entrySize := 33 + len(isoName)
		if entrySize%2 != 0 {
			entrySize++
		}
		writeDirEntry(data, entryOff, fileSectors[i], len(f.content), false, isoName)
		entryOff += entrySize
	}

	// File data
	for i, f := range files {
		fileOffset := fileSectors[i] * sectorSize
		for j := 0; j < len(f.content) && fileOffset+j < len(data); j++ {
			data[fileOffset+j] = f.content[j]
		}
	}

	return os.WriteFile(isoPath, data, 0644)
}

func writePVD(data []byte, offset, totalSectors int) {
	data[offset] = 1 // Type
	copy(data[offset+1:], "CD001")
	data[offset+6] = 1 // Version

	// Volume ID
	volID := volumeID
	for len(volID) < 32 {
		volID += " "
	}
	copy(data[offset+40:], volID[:32])

	// Total size (both-endian)
	writeBothEndian32(data, offset+80, uint32(totalSectors*sectorSize))

	// Volume set size
	writeBothEndian16(data, offset+102, 1)
	// Volume sequence number
	writeBothEndian16(data, offset+106, 1)
	// Logical block size
	writeBothEndian16(data, offset+128, sectorSize)

	// Path table location
	binary.LittleEndian.PutUint32(data[offset+144:], uint32(20))

	// Root directory location
	writeBothEndian32(data, offset+158, 20)

	// Volume creation time
	now := time.Now()
	timeStr := fmt.Sprintf("%04d%02d%02d%02d%02d%02d%02d",
		now.Year(), now.Month(), now.Day(),
		now.Hour(), now.Minute(), now.Second(), 0)
	copy(data[offset+813:], timeStr[:16])

	data[offset+881] = 1 // File structure version
}

func writeDirEntry(data []byte, offset, sector, size int, isDir bool, name string) {
	nameLen := len(name)
	recordLen := 33 + nameLen
	if recordLen%2 != 0 {
		recordLen++
	}

	data[offset] = byte(recordLen)
	data[offset+1] = 0 // Extended attr length

	// Location (both-endian)
	writeBothEndian32(data, offset+2, uint32(sector))
	// Data length (both-endian)
	writeBothEndian32(data, offset+10, uint32(size))

	// Date/time
	now := time.Now()
	data[offset+18] = byte(now.Year() - 1900)
	data[offset+19] = byte(now.Month())
	data[offset+20] = byte(now.Day())
	data[offset+21] = byte(now.Hour())
	data[offset+22] = byte(now.Minute())
	data[offset+23] = byte(now.Second())
	data[offset+24] = 0 // timezone

	if isDir {
		data[offset+25] = 2 // File flags (directory)
	} else {
		data[offset+25] = 0 // File flags (file)
	}

	data[offset+28] = 1 // File unit size
	data[offset+29] = 0 // Interleave gap

	data[offset+32] = byte(nameLen)
	copy(data[offset+33:], name)
}

func writeBothEndian32(data []byte, offset int, val uint32) {
	binary.LittleEndian.PutUint32(data[offset:], val)
	binary.BigEndian.PutUint32(data[offset+4:], val)
}

func writeBothEndian16(data []byte, offset int, val uint16) {
	binary.LittleEndian.PutUint16(data[offset:], val)
	binary.BigEndian.PutUint16(data[offset+2:], val)
}

func toISO9660Name(name string) string {
	upper := strings.ToUpper(name)
	dotPos := strings.Index(upper, ".")
	if dotPos == -1 {
		if len(upper) > 8 {
			upper = upper[:8]
		}
		return upper + ";1"
	}
	base := upper[:dotPos]
	ext := upper[dotPos+1:]
	if len(base) > 8 {
		base = base[:8]
	}
	if len(ext) > 3 {
		ext = ext[:3]
	}
	return base + "." + ext + ";1"
}
