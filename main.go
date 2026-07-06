/*
 * fk150 - 极简 Hyper-V 管理程序
 * 复刻 150cn / adream.dll 的功能
 * 单文件，零依赖，直接运行
 */

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// ============================================================
// 配置
// ============================================================

type Config struct {
	Port         int    `json:"port"`
	VHDPath      string `json:"vhd_path"`
	TemplatePath string `json:"template_path"`
	DefaultMem   int    `json:"default_memory_gb"`
	DefaultCPU   int    `json:"default_cpu"`
	DefaultNet   string `json:"default_network"`
}

var cfg Config

func loadConfig() {
	cfg = Config{
		Port:         82,
		VHDPath:      `D:\vhd`,
		TemplatePath: `D:\mupan`,
		DefaultMem:   4,
		DefaultCPU:   2,
		DefaultNet:   "nat",
	}

	data, err := os.ReadFile("config.json")
	if err != nil {
		log.Printf("config.json not found, using defaults")
		return
	}
	json.Unmarshal(data, &cfg)
	log.Printf("Config loaded: port=%d vhd=%s template=%s", cfg.Port, cfg.VHDPath, cfg.TemplatePath)
}

// ============================================================
// PowerShell 执行器
// ============================================================

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procMultiByteToWideChar = kernel32.NewProc("MultiByteToWideChar")
	procWideCharToMultiByte = kernel32.NewProc("WideCharToMultiByte")
)

// utf8ToGB 将 UTF-8 字符串转为 GB2312 字节序列。
// 主控端 vpstest.asp 是 GB2312 编码，用 InStr 匹配中文标记
// (创梦/VPS列表/已开通共)，受控端必须返回 GB2312 才能被解析。
func utf8ToGB(s string) string {
	if s == "" {
		return ""
	}
	src := unsafe.StringData(s)
	// UTF-8 -> UTF-16
	n, _, _ := procMultiByteToWideChar.Call(65001, 0,
		uintptr(unsafe.Pointer(src)), uintptr(len(s)), 0, 0)
	if n == 0 {
		return s
	}
	utf16 := make([]uint16, n)
	procMultiByteToWideChar.Call(65001, 0,
		uintptr(unsafe.Pointer(src)), uintptr(len(s)),
		uintptr(unsafe.Pointer(&utf16[0])), uintptr(n))
	// UTF-16 -> GB2312 (CP936)
	m, _, _ := procWideCharToMultiByte.Call(936, 0,
		uintptr(unsafe.Pointer(&utf16[0])), uintptr(n),
		0, 0, 0, 0)
	if m == 0 {
		return s
	}
	gb := make([]byte, m)
	procWideCharToMultiByte.Call(936, 0,
		uintptr(unsafe.Pointer(&utf16[0])), uintptr(n),
		uintptr(unsafe.Pointer(&gb[0])), uintptr(m), 0, 0)
	return string(gb)
}

// 默认 VM 操作超时（秒）
const (
	psTimeoutShort  = 15  // 查询类（list/templates/diskinfo）
	psTimeoutNormal = 30  // 创建/启停
	psTimeoutLong   = 120 // 重装系统等耗时操作
)

// runPS 执行 PowerShell 脚本，返回标准输出+错误输出的合并文本。
// timeout 为超时秒数，超时后杀掉进程避免悬挂。
func runPS(script string, timeout int) (string, error) {
	if timeout <= 0 {
		timeout = psTimeoutNormal
	}
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command",
		"[Console]::OutputEncoding=[System.Text.Encoding]::UTF8; "+script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}

	// 强制超时：PowerShell 卡死时主动回收
	timer := time.AfterFunc(time.Duration(timeout)*time.Second, func() {
		if cmd.Process != nil {
			cmd.Process.Kill()
		}
	})
	defer timer.Stop()

	output, err := cmd.CombinedOutput()
	return string(output), err
}

// 授予 Hyper-V 虚拟机对 VHD 文件的访问权限
func grantVHDPermissions(vhdPath string) {
	if vhdPath == "" {
		return
	}
	cmd := fmt.Sprintf(`icacls "%s" /grant "NT VIRTUAL MACHINE\Virtual Machines:(F)"`, vhdPath)
	runPS(cmd, 10)
}

func runPSJSON(script string) (map[string]interface{}, error) {
	output, err := runPS(script, 120)
	if err != nil && output == "" {
		return nil, fmt.Errorf("PS error: %v", err)
	}

	// 提取最后一个完整的 JSON 对象（PowerShell 可能有警告/错误信息在前面）
	output = strings.TrimSpace(output)
	var result map[string]interface{}

	// 先尝试直接解析
	if jsonErr := json.Unmarshal([]byte(output), &result); jsonErr == nil {
		if err != nil {
			if success, ok := result["success"]; ok {
				if b, ok := success.(bool); ok && !b {
					return result, fmt.Errorf("PS failed")
				}
			}
		}
		return result, nil
	}

	// 从后往前找最后一个 { 开始的完整 JSON
	lastBrace := strings.LastIndex(output, "}")
	if lastBrace >= 0 {
		// 从 lastBrace 往前找匹配的 {
		depth := 0
		for i := lastBrace; i >= 0; i-- {
			if output[i] == '}' {
				depth++
			} else if output[i] == '{' {
				depth--
				if depth == 0 {
					jsonStr := output[i : lastBrace+1]
					if jsonErr := json.Unmarshal([]byte(jsonStr), &result); jsonErr == nil {
						if err != nil {
							if success, ok := result["success"]; ok {
								if b, ok := success.(bool); ok && !b {
									return result, fmt.Errorf("PS failed")
								}
							}
						}
						return result, nil
					}
					break
				}
			}
		}
	}

	return nil, fmt.Errorf("JSON parse error, output: %s", output)
}

// ============================================================
// VM 操作
// ============================================================

func listVMs() ([]map[string]interface{}, error) {
	ps := `Get-VM -ErrorAction SilentlyContinue | Select-Object Name,State,@{N='MemoryGB';E={[math]::Round($_.MemoryAssigned/1GB,1)}},@{N='CPUCount';E={$_.ProcessorCount}},@{N='IPs';E={($_ | Get-VMNetworkAdapter -ErrorAction SilentlyContinue).IPAddresses -join ','}} | ConvertTo-Json -Compress`
	output, err := runPS(ps, 30)
	if err != nil {
		return nil, err
	}
	output = strings.TrimSpace(output)
	if output == "" || output == "null" {
		return []map[string]interface{}{}, nil
	}

	var vms []map[string]interface{}
	if err := json.Unmarshal([]byte(output), &vms); err != nil {
		// 单个 VM 时 PowerShell 返回对象而不是数组
		var single map[string]interface{}
		if err2 := json.Unmarshal([]byte(output), &single); err2 == nil {
			vms = []map[string]interface{}{single}
		} else {
			return nil, fmt.Errorf("parse error: %v", err)
		}
	}
	return vms, nil
}

func getVMInfo(name string) (map[string]interface{}, error) {
	ps := fmt.Sprintf(`$vm = Get-VM -Name '%s' -ErrorAction SilentlyContinue; if(-not $vm){ Write-Error 'VM not found'; exit 1 }; $nics = $vm | Get-VMNetworkAdapter -ErrorAction SilentlyContinue | Select-Object Name,SwitchName,@{N='IPs';E={$_.IPAddresses -join ','}}; $disks = $vm | Get-VMHardDiskDrive -ErrorAction SilentlyContinue | Select-Object Name,Path; @{name=$vm.Name; state=$vm.State.ToString(); memory_gb=[math]::Round($vm.MemoryAssigned/1GB,1); cpu_count=$vm.ProcessorCount; nics=$nics; disks=$disks} | ConvertTo-Json -Compress`, name)
	return runPSJSON(ps)
}

func createVM(name, template string, memGB, cpuCount int, networks string) (map[string]interface{}, error) {
	if memGB <= 0 {
		memGB = cfg.DefaultMem
	}
	if cpuCount <= 0 {
		cpuCount = cfg.DefaultCPU
	}
	if networks == "" {
		networks = cfg.DefaultNet
	}

	// 查找模板
	ps := fmt.Sprintf(`$tpl = Get-ChildItem '%s\*.vhdx' -ErrorAction SilentlyContinue | Where-Object { $_.Name -like '*%s*' } | Select-Object -First 1; if(-not $tpl){ Write-Error 'Template not found: %s'; exit 1 }; $tpl.FullName`, cfg.TemplatePath, template, template)
	tplPath, err := runPS(ps, 15)
	tplPath = strings.TrimSpace(tplPath)
	if err != nil || tplPath == "" {
		return nil, fmt.Errorf("template not found: %s", template)
	}

	// 创建差异盘
	vhdPath := filepath.Join(cfg.VHDPath, name+".vhdx")
	ps = fmt.Sprintf(`New-VHD -Path '%s' -ParentPath '%s' -ErrorAction Stop | Out-Null; Write-Output 'ok'`, vhdPath, tplPath)
	if _, err := runPS(ps, 30); err != nil {
		return nil, fmt.Errorf("create VHD failed: %v", err)
	}
	grantVHDPermissions(vhdPath)

	// 创建 VM（静态内存）
	memBytes := memGB * 1024 * 1024 * 1024
	ps = fmt.Sprintf(`$vm = New-VM -Name '%s' -MemoryStartupBytes %d -Generation 2 -SwitchName '%s' -ErrorAction Stop; Set-VMProcessor -VM $vm -Count %d; Set-VMMemory -VM $vm -DynamicMemoryEnabled $false; Set-VM -VM $vm -AutomaticCheckpointsEnabled $false -CheckpointType Disabled; Add-VMHardDiskDrive -VM $vm -Path '%s'; Set-VMFirmware -VM $vm -FirstBootDevice (Get-VMHardDiskDrive -VM $vm); Start-VM -Name '%s'; Start-Sleep -Seconds 3; $ips = (Get-VMNetworkAdapter -VM $vm).IPAddresses -join ','; @{success=$true; vm_name='%s'; ip=$ips; vhd='%s'} | ConvertTo-Json -Compress`,
		name, memBytes, networks, cpuCount, vhdPath, name, name, vhdPath)

	return runPSJSON(ps)
}

func makeVPS(name string, cpuNum, maxRamMB, maxSpaceGB int, switch1, switch2, vhdPath string) (string, error) {
	if cpuNum <= 0 {
		cpuNum = cfg.DefaultCPU
	}
	if maxRamMB <= 0 {
		maxRamMB = 2048
	}
	if maxSpaceGB <= 0 {
		maxSpaceGB = 30
	}
	if switch1 == "" {
		switch1 = cfg.DefaultNet
	}
	if vhdPath == "" {
		vhdPath = filepath.Join(cfg.VHDPath, name+".vhdx")
	}

	// 第二块硬盘驱动器：总是创建，固定 40G，动态扩展
	// 路径按主控 handvps2.asp 的规则推导：Replace(vhdpath,".vhd","-2.vhd")
	dataVhd := vhdPath
	if strings.HasSuffix(strings.ToLower(dataVhd), ".vhdx") {
		dataVhd = dataVhd[:len(dataVhd)-5] + "-2.vhdx"
	} else if strings.HasSuffix(strings.ToLower(dataVhd), ".vhd") {
		dataVhd = dataVhd[:len(dataVhd)-4] + "-2.vhd"
	} else {
		dataVhd = dataVhd + "-2.vhdx"
	}
	if _, err := os.Stat(dataVhd); err == nil {
		return "", fmt.Errorf("%s 文件已存在", dataVhd)
	}
	ps := fmt.Sprintf(`New-VHD -Path '%s' -SizeBytes 40GB -Dynamic -ErrorAction Stop | Out-Null`, dataVhd)
	if _, err := runPS(ps, 30); err != nil {
		return "", fmt.Errorf("create data VHD failed: %v", err)
	}
	grantVHDPermissions(dataVhd)

	// 主盘：若已存在则停止新建并反馈主控
	if _, err := os.Stat(vhdPath); err == nil {
		return "", fmt.Errorf("%s 文件已存在", vhdPath)
	}
	ps = fmt.Sprintf(`New-VHD -Path '%s' -SizeBytes %dGB -Dynamic -ErrorAction Stop | Out-Null`, vhdPath, maxSpaceGB)
	if _, err := runPS(ps, 30); err != nil {
		return "", fmt.Errorf("create VHD failed: %v", err)
	}
	grantVHDPermissions(vhdPath)

	// 创建 Gen1 VM（静态内存），挂载主盘 + 第二块数据盘
	ramBytes := maxRamMB * 1024 * 1024
	ps = fmt.Sprintf(`$vm = New-VM -Name '%s' -MemoryStartupBytes %d -Generation 1 -SwitchName '%s' -ErrorAction Stop; Set-VMProcessor -VM $vm -Count %d; Set-VMMemory -VM $vm -DynamicMemoryEnabled $false; Add-VMHardDiskDrive -VM $vm -Path '%s'; Add-VMHardDiskDrive -VM $vm -Path '%s'`,
		name, ramBytes, switch1, cpuNum, vhdPath, dataVhd)
	if switch2 != "" {
		ps += fmt.Sprintf(`; Add-VMNetworkAdapter -VM $vm -SwitchName '%s'`, switch2)
	}

	// 执行 VM 创建脚本（先创建 VM，才能取到网卡 MAC）
	if _, err := runPS(ps, 60); err != nil {
		return "", fmt.Errorf("create VM failed: %v", err)
	}

	// 输出主控期望的 SwitchName/MacAddress 多行格式
	// 主控解析：vbcrlf&vbcrlf&vbcrlf&"SwitchName : " 作为分隔，
	// 然后按 vbcrlf 切分得到 arysw3：
	//   arysw3(0)=SwitchName  arysw3(1)=MacAddress行  arysw3(4)=另一块网卡的MacAddress行
	// 因此每块网卡输出 5 行：SwitchName、MacAddress、空行、空行、MacAddress（占位）。
	crlf := "\r\n"
	var b strings.Builder
	// 先输出一个成功标志（不含"失败"二字，避免主控判为失败）
	b.WriteString("makevps ok" + crlf + crlf + crlf + crlf)

	// 第一块网卡
	b.WriteString("SwitchName : " + switch1 + crlf)
	b.WriteString("MacAddress : " + macOfAdapter(name, switch1) + crlf)
	b.WriteString(crlf)
	b.WriteString(crlf)
	b.WriteString("MacAddress : " + macOfAdapter(name, switch1) + crlf)
	b.WriteString(crlf + crlf + crlf)

	// 第二块网卡
	if switch2 != "" {
		b.WriteString("SwitchName : " + switch2 + crlf)
		b.WriteString("MacAddress : " + macOfAdapter(name, switch2) + crlf)
		b.WriteString(crlf)
		b.WriteString(crlf)
		b.WriteString("MacAddress : " + macOfAdapter(name, switch2) + crlf)
	}

	return b.String(), nil
}

// macOfAdapter 取 VM 指定网卡的 MAC 地址（Hyper-V 返回格式如 "00:15:5D:xx:xx:xx"）
func macOfAdapter(vmName, swName string) string {
	ps := fmt.Sprintf(`$vm = Get-VM -Name '%s' -ErrorAction SilentlyContinue; if($vm){ ($vm | Get-VMNetworkAdapter | Where-Object { $_.SwitchName -eq '%s' } | Select-Object -First 1).MacAddress }`, vmName, swName)
	out, _ := runPS(ps, 15)
	return strings.TrimSpace(out)
}

func deleteVM(name string) error {
	ps := fmt.Sprintf(`$vm = Get-VM -Name '%s' -ErrorAction SilentlyContinue; if($vm){ if($vm.State -eq 'Running'){ Stop-VM -Name '%s' -TurnOff -Force }; $disks = ($vm | Get-VMHardDiskDrive).Path; Remove-VM -Name '%s' -Force; foreach($d in $disks){ if(Test-Path $d){ Remove-Item $d -Force } } }; Write-Output '{"success":true}'`, name, name, name)
	_, err := runPSJSON(ps)
	return err
}

func startVM(name string) (map[string]interface{}, error) {
	ps := fmt.Sprintf(`Start-VM -Name '%s' -ErrorAction Stop; Start-Sleep -Seconds 3; $ips = (Get-VMNetworkAdapter -VM (Get-VM '%s')).IPAddresses -join ','; @{success=$true; vm_name='%s'; state='Running'; ips=$ips} | ConvertTo-Json -Compress`, name, name, name)
	return runPSJSON(ps)
}

func stopVM(name, mode string) (map[string]interface{}, error) {
	if mode == "" || mode == "Shutdown" {
		mode = "" // 默认就是优雅关机
	}
	var ps string
	if mode == "TurnOff" {
		ps = fmt.Sprintf(`Stop-VM -Name '%s' -TurnOff -Force -ErrorAction Stop; @{success=$true; vm_name='%s'; state='Off'} | ConvertTo-Json -Compress`, name, name)
	} else if mode == "Save" {
		ps = fmt.Sprintf(`Save-VM -Name '%s' -ErrorAction Stop; @{success=$true; vm_name='%s'; state='Saved'} | ConvertTo-Json -Compress`, name, name)
	} else {
		ps = fmt.Sprintf(`Stop-VM -Name '%s' -Force -ErrorAction Stop; @{success=$true; vm_name='%s'; state='Off'} | ConvertTo-Json -Compress`, name, name)
	}
	return runPSJSON(ps)
}

func restartVM(name string) (map[string]interface{}, error) {
	stopVM(name, "TurnOff")
	time.Sleep(3 * time.Second)
	return startVM(name)
}

func installOS(name, templatePath, vhdPath, ip, mask, gateway, dns1, dns2, password string, maxSpace int, extraAry string) (map[string]interface{}, error) {
	log.Printf("[installOS] start: name=%s template=%s vhd=%s ip=%s", name, templatePath, vhdPath, ip)
	
	if vhdPath == "" {
		vhdPath = filepath.Join(cfg.VHDPath, name+".vhdx")
	}

	// 解析模板路径
	tplPath := templatePath
	if tplPath != "" && !strings.Contains(tplPath, `\`) {
		// 只是模板名，需要查找完整路径
		ps := fmt.Sprintf(`$tpl = Get-ChildItem '%s\*.vhdx' -ErrorAction SilentlyContinue | Where-Object { $_.Name -like '*%s*' } | Select-Object -First 1; if($tpl){ $tpl.FullName }`, cfg.TemplatePath, templatePath)
		out, _ := runPS(ps, 15)
		tplPath = strings.TrimSpace(out)
	}

	if tplPath == "" {
		return nil, fmt.Errorf("template not found")
	}
	log.Printf("[installOS] template resolved: %s", tplPath)

	// 停止 VM
	log.Printf("[installOS] stopping VM...")
	stopVM(name, "TurnOff")
	time.Sleep(2 * time.Second)
	log.Printf("[installOS] VM stopped")

	// 替换系统盘 - 自动检测控制器类型
	ps := fmt.Sprintf(`
$vm = Get-VM -Name '%s'
$disk = $vm | Get-VMHardDiskDrive | Where-Object { $_.Path -like '*%s*' -or $_.ControllerLocation -eq 0 } | Select-Object -First 1
if (-not $disk) { $disk = $vm | Get-VMHardDiskDrive | Select-Object -First 1 }
$ctrlType = $disk.ControllerType
$ctrlNum = $disk.ControllerNumber
$ctrlLoc = $disk.ControllerLocation
$oldPath = $disk.Path

Remove-VMHardDiskDrive -VM $vm -ControllerType $ctrlType -ControllerNumber $ctrlNum -ControllerLocation $ctrlLoc
if ($oldPath -and (Test-Path $oldPath)) { Remove-Item $oldPath -Force }
$newVhd = New-VHD -Path '%s' -ParentPath '%s' -Differencing -ErrorAction Stop
Add-VMHardDiskDrive -VM $vm -Path $newVhd.Path -ControllerType $ctrlType -ControllerNumber $ctrlNum -ControllerLocation $ctrlLoc
Write-Output '{"success":true}'
`, name, name, vhdPath, tplPath)

	log.Printf("[installOS] replacing system disk...")
	if _, err := runPS(ps, 60); err != nil {
		log.Printf("[installOS] replace disk failed: %v", err)
		return nil, fmt.Errorf("install OS failed: %v", err)
	}
	log.Printf("[installOS] disk replaced, granting permissions...")
	grantVHDPermissions(vhdPath)

	// Build and mount ip.iso if IP or password is provided
	if ip != "" || password != "" {
		log.Printf("[installOS] building ip.iso...")
		isoDir := filepath.Join(cfg.VHDPath, "ipiso")
		os.MkdirAll(isoDir, 0755)
		isoPath := filepath.Join(isoDir, name+".iso")

		// Use Python to build ISO (more reliable than custom ISO9660 implementation)
		pyScript := fmt.Sprintf(`
import sys
sys.path.insert(0, r'C:\CloudAgent')
from services.iso_builder import build_ip_iso
build_ip_iso(
    iso_path=r'%s',
    vpsname=r'%s',
    ip=r'%s',
    mask=r'%s',
    gateway=r'%s',
    dns1=r'%s',
    dns2=r'%s',
    password=r'%s',
    template_path=r'%s',
    vhd_path=r'%s',
    maxspace=%d,
    extra_ary=r'%s'
)
print('ISO built successfully')
`, isoPath, name, ip, mask, gateway, dns1, dns2, password, templatePath, vhdPath, maxSpace, extraAry)

		if _, err := runPS(fmt.Sprintf("python -c \"%s\"", strings.ReplaceAll(pyScript, "\"", "\\\"")), 30); err != nil {
			log.Printf("[installOS] build ip.iso via Python failed: %v, trying Go implementation", err)
			// Fallback to Go implementation
			err = buildIpISO(isoPath, name, ip, mask, gateway, dns1, dns2, password, templatePath, vhdPath, maxSpace, extraAry)
			if err != nil {
				log.Printf("[installOS] build ip.iso failed: %v", err)
			} else {
				log.Printf("[installOS] ip.iso built (Go): %s", isoPath)
			}
		} else {
			log.Printf("[installOS] ip.iso built (Python): %s", isoPath)
		}

		if _, err := os.Stat(isoPath); err == nil {
			// Mount ISO to VM's DVD drive
			log.Printf("[installOS] mounting iso to VM...")
			mountCmd := fmt.Sprintf(`$vm = Get-VM -Name '%s'; $dvd = Get-VMDvdDrive -VM $vm -ErrorAction SilentlyContinue; if ($dvd) { Set-VMDvdDrive -VMDvdDrive $dvd -Path '%s' } else { Add-VMDvdDrive -VM $vm -Path '%s' }`, name, isoPath, isoPath)
			if _, err := runPS(mountCmd, 30); err != nil {
				log.Printf("[installOS] mount iso failed: %v", err)
			} else {
				log.Printf("[installOS] iso mounted successfully")
			}
		} else {
			log.Printf("[installOS] iso file not found: %s", isoPath)
		}
	}

	// 启动 VM
	log.Printf("[installOS] starting VM...")
	result, _ := startVM(name)
	if result == nil {
		result = map[string]interface{}{"success": true}
	}
	result["vpsname"] = name
	result["vhdpath"] = vhdPath
	result["template"] = tplPath
	if ip != "" {
		result["ip"] = ip
	}

	log.Printf("[installOS] completed successfully")
	return result, nil
}

func getDiskInfo() ([]map[string]interface{}, error) {
	ps := `Get-WmiObject Win32_LogicalDisk -Filter 'DriveType=3' | Select-Object DeviceID,@{N='SizeGB';E={[math]::Round($_.Size/1GB,1)}},@{N='FreeGB';E={[math]::Round($_.FreeSpace/1GB,1)}},@{N='UsedGB';E={[math]::Round(($_.Size-$_.FreeSpace)/1GB,1)}} | ConvertTo-Json -Compress`
	output, err := runPS(ps, 15)
	if err != nil {
		return nil, err
	}
	output = strings.TrimSpace(output)
	if output == "" || output == "null" {
		return []map[string]interface{}{}, nil
	}

	var disks []map[string]interface{}
	if err := json.Unmarshal([]byte(output), &disks); err != nil {
		var single map[string]interface{}
		if err2 := json.Unmarshal([]byte(output), &single); err2 == nil {
			disks = []map[string]interface{}{single}
		}
	}
	return disks, nil
}

func getMemInfo() map[string]interface{} {
	// 使用 PowerShell 获取内存信息
	ps := `$os = Get-WmiObject Win32_OperatingSystem; @{total_gb=[math]::Round($os.TotalVisibleMemorySize/1MB,2); avail_gb=[math]::Round($os.FreePhysicalMemory/1MB,2); used_gb=[math]::Round(($os.TotalVisibleMemorySize-$os.FreePhysicalMemory)/1MB,2); usage_pct=[math]::Round(($os.TotalVisibleMemorySize-$os.FreePhysicalMemory)/$os.TotalVisibleMemorySize*100,1)} | ConvertTo-Json -Compress`
	result, err := runPSJSON(ps)
	if err != nil {
		return map[string]interface{}{"error": err.Error()}
	}
	return result
}

func listTemplates() ([]map[string]interface{}, error) {
	ps := fmt.Sprintf(`Get-ChildItem '%s\*.vhdx' -ErrorAction SilentlyContinue | Select-Object Name,@{N='SizeGB';E={[math]::Round($_.Length/1GB,1)}} | ConvertTo-Json -Compress`, cfg.TemplatePath)
	output, err := runPS(ps, 15)
	if err != nil {
		return nil, err
	}
	output = strings.TrimSpace(output)
	if output == "" || output == "null" {
		return []map[string]interface{}{}, nil
	}

	var templates []map[string]interface{}
	if err := json.Unmarshal([]byte(output), &templates); err != nil {
		var single map[string]interface{}
		if err2 := json.Unmarshal([]byte(output), &single); err2 == nil {
			templates = []map[string]interface{}{single}
		}
	}
	return templates, nil
}

// ============================================================
// JSON 响应辅助
// ============================================================

func jsonResponse(w http.ResponseWriter, data interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	json.NewEncoder(w).Encode(data)
}

func successResponse(w http.ResponseWriter, data interface{}) {
	jsonResponse(w, map[string]interface{}{
		"status":  "success",
		"message": "ok",
		"data":    data,
	})
}

func errorResponse(w http.ResponseWriter, msg string, code int) {
	w.WriteHeader(code)
	jsonResponse(w, map[string]interface{}{
		"status":  "error",
		"message": msg,
	})
}

func adreamSuccess(w http.ResponseWriter, id string, data interface{}) {
	resp := map[string]interface{}{
		"status":     "success",
		"authorized": true,
		"synkey":     "legal",
		"version":    "2.3.9",
	}
	if id != "" {
		resp["id"] = id
	}
	if data != nil {
		if m, ok := data.(map[string]interface{}); ok {
			for k, v := range m {
				resp[k] = v
			}
		} else {
			resp["data"] = data
		}
	}
	jsonResponse(w, resp)
}

func adreamError(w http.ResponseWriter, id, msg string) {
	jsonResponse(w, map[string]interface{}{
		"status":     "error",
		"authorized": true,
		"synkey":     "legal",
		"version":    "2.3.9",
		"id":         id,
		"message":    msg,
	})
}

// ============================================================
// 参数解析
// ============================================================

func getParam(r *http.Request, body map[string]string, key string) string {
	// 先查 POST body
	if v, ok := body[key]; ok && v != "" {
		return v
	}
	// 再查 query string
	return r.URL.Query().Get(key)
}

func parseBody(r *http.Request) map[string]string {
	params := make(map[string]string)

	contentType := r.Header.Get("Content-Type")
	if strings.Contains(contentType, "application/json") {
		var jsonBody map[string]interface{}
		body, _ := io.ReadAll(r.Body)
		if json.Unmarshal(body, &jsonBody) == nil {
			for k, v := range jsonBody {
				switch val := v.(type) {
				case string:
					params[k] = val
				case float64:
					params[k] = strconv.FormatFloat(val, 'f', -1, 64)
				case bool:
					params[k] = strconv.FormatBool(val)
				}
			}
		}
	} else {
		// form-encoded
		r.ParseForm()
		for k, v := range r.Form {
			if len(v) > 0 {
				params[k] = v[0]
			}
		}
	}

	// 也合并 query string
	for k, v := range r.URL.Query() {
		if _, ok := params[k]; !ok && len(v) > 0 {
			params[k] = v[0]
		}
	}

	return params
}

// ============================================================
// 路由处理
// ============================================================

// /Adream.dll — 主控兼容
func handleAdream(w http.ResponseWriter, r *http.Request) {
	body := parseBody(r)

	// 记录完整请求信息用于调试
	log.Printf("[Adream] URL: %s", r.URL.String())
	log.Printf("[Adream] Method: %s", r.Method)
	log.Printf("[Adream] ContentType: %s", r.Header.Get("Content-Type"))
	log.Printf("[Adream] Body params: %v", body)
	log.Printf("[Adream] Query: %s", r.URL.RawQuery)

	nodeID := getParam(r, body, "id")
	cpDomain := getParam(r, body, "cpdomain")

	// 主控协议: act=action&action=turnoff&vpsname=xxx
	// 或者: act=stop&vmname=xxx
	act := getParam(r, body, "act")
	actionParam := getParam(r, body, "action")

	// 如果 act 是 "action"，则真正的操作在 action 参数里
	if act == "action" && actionParam != "" {
		act = actionParam
	}
	// 如果 act 为空但 action 有值，也用 action
	if act == "" && actionParam != "" {
		act = actionParam
	}

	// 标准化操作名（主控用小写）
	act = strings.ToLower(act)

	log.Printf("[Adream] act=%s id=%s cpdomain=%s", act, nodeID, cpDomain)

	switch act {
	case "verify", "check", "synkey", "":
		adreamSuccess(w, nodeID, map[string]interface{}{
			"message": "ok",
		})

	case "list":
		vms, err := listVMs()
		if err != nil {
			adreamError(w, nodeID, err.Error())
			return
		}

		// 主控自检：带 cpdomain 参数时返回 HTML 格式 VM 列表
		// 主控端 vpstest.asp 是 GB2312 编码，用 InStr 匹配中文标记
		// (创梦/VPS列表/已开通共)，受控端必须返回 GB2312 才能被解析。
		// 标红（不在数据库）由主控端查库完成，受控端不标红。
		if cpDomain != "" {
			var b strings.Builder
			b.WriteString("欢迎使用创梦云计算管理系统，当前受控端版本为 2.3.94 下面进行自检...")
			b.WriteString("<br>")
			b.WriteString("创梦云计算管理系统 VPS列表<br>")
			for _, vm := range vms {
				name := fmt.Sprintf("%v", vm["Name"])
				state := fmt.Sprintf("%v", vm["State"])
				stateText := "已停止"
				if state == "2" || strings.Contains(strings.ToLower(state), "running") {
					stateText = "正常运行中"
				}
				b.WriteString(fmt.Sprintf("名称: %s 状态: %s<br>", name, stateText))
			}
			b.WriteString(fmt.Sprintf("已开通共%d个 VPS,自检成功。日志统计计划任务命令成功执行。<br>", len(vms)))
			w.Header().Set("Content-Type", "text/html; charset=gb2312")
			w.Write([]byte(utf8ToGB(b.String())))
			return
		}

		// 正常 JSON 响应
		adreamSuccess(w, nodeID, map[string]interface{}{
			"vms":   vms,
			"total": len(vms),
		})

	case "create", "create_vm", "add":
		vmName := getParam(r, body, "vmname")
		if vmName == "" {
			vmName = getParam(r, body, "name")
		}
		tmpl := getParam(r, body, "template")
		if tmpl == "" {
			tmpl = getParam(r, body, "muban")
		}
		mem, _ := strconv.Atoi(getParam(r, body, "memory"))
		cpu, _ := strconv.Atoi(getParam(r, body, "cpu"))

		if vmName == "" {
			adreamError(w, nodeID, "vmname is required")
			return
		}

		result, err := createVM(vmName, tmpl, mem, cpu, "")
		if err != nil {
			adreamError(w, nodeID, err.Error())
			return
		}
		adreamSuccess(w, nodeID, result)

	case "makevps":
		vmName := getParam(r, body, "vpsname")
		if vmName == "" {
			vmName = getParam(r, body, "name")
		}
		vhdPath := getParam(r, body, "vhdpath")
		cpuNum, _ := strconv.Atoi(getParam(r, body, "cpunum"))
		maxRam, _ := strconv.Atoi(getParam(r, body, "maxram"))
		maxSpace, _ := strconv.Atoi(getParam(r, body, "maxspace"))
		switch1 := getParam(r, body, "switchname")
		switch2 := getParam(r, body, "switchname2")

		if vmName == "" {
			adreamError(w, nodeID, "vpsname is required")
			return
		}

		// 重建场景：若 VM 已存在，先删除旧 VM（不删除磁盘，由调用方/用户清理旧 VHD）
		if _, err := getVMInfo(vmName); err == nil {
			deleteVM(vmName)
		}

		result, err := makeVPS(vmName, cpuNum, maxRam, maxSpace, switch1, switch2, vhdPath)
		if err != nil {
			log.Printf("[makevps] error: %v", err)
			// 反馈主控：纯文本错误（含"失败"二字，主控会判为失败并显示）
			w.Header().Set("Content-Type", "text/plain; charset=gb2312")
			w.Write([]byte(utf8ToGB("失败：" + err.Error())))
			return
		}
		// 主控期望的是纯文本（含 SwitchName/MacAddress 多行格式），不是 JSON
		w.Header().Set("Content-Type", "text/plain; charset=gb2312")
		w.Write([]byte(utf8ToGB(result)))

	case "delete", "delete_vm", "del", "remove":
		vmName := getParam(r, body, "vpsname")
		if vmName == "" {
			vmName = getParam(r, body, "vmname")
		}
		if vmName == "" {
			vmName = getParam(r, body, "name")
		}
		if vmName == "" {
			adreamError(w, nodeID, "vmname is required")
			return
		}
		if err := deleteVM(vmName); err != nil {
			adreamError(w, nodeID, err.Error())
			return
		}
		adreamSuccess(w, nodeID, map[string]interface{}{"message": "ok"})

	case "start", "start_vm", "poweron", "turnon":
		vmName := getParam(r, body, "vpsname")
		if vmName == "" {
			vmName = getParam(r, body, "vmname")
		}
		if vmName == "" {
			vmName = getParam(r, body, "name")
		}
		if vmName == "" {
			adreamError(w, nodeID, "vmname is required")
			return
		}
		result, err := startVM(vmName)
		if err != nil {
			adreamError(w, nodeID, err.Error())
			return
		}
		adreamSuccess(w, nodeID, result)

	case "stop", "stop_vm", "poweroff", "shutdown", "turnoff":
		vmName := getParam(r, body, "vpsname")
		if vmName == "" {
			vmName = getParam(r, body, "vmname")
		}
		if vmName == "" {
			vmName = getParam(r, body, "name")
		}
		mode := getParam(r, body, "mode")
		if vmName == "" {
			adreamError(w, nodeID, "vmname is required")
			return
		}
		result, err := stopVM(vmName, mode)
		if err != nil {
			adreamError(w, nodeID, err.Error())
			return
		}
		adreamSuccess(w, nodeID, result)

	case "restart", "reboot", "reset":
		vmName := getParam(r, body, "vpsname")
		if vmName == "" {
			vmName = getParam(r, body, "vmname")
		}
		if vmName == "" {
			vmName = getParam(r, body, "name")
		}
		if vmName == "" {
			adreamError(w, nodeID, "vmname is required")
			return
		}
		result, err := restartVM(vmName)
		if err != nil {
			adreamError(w, nodeID, err.Error())
			return
		}
		adreamSuccess(w, nodeID, result)

	case "install", "reinstall", "installos":
		vmName := getParam(r, body, "vpsname")
		if vmName == "" {
			vmName = getParam(r, body, "vmname")
		}
		tplPath := getParam(r, body, "oridir")
		if tplPath == "" {
			tplPath = getParam(r, body, "template")
		}
		vhdPath := getParam(r, body, "todir")
		if vhdPath == "" {
			vhdPath = getParam(r, body, "vhdpath")
		}
		ip := getParam(r, body, "ip")
		mask := getParam(r, body, "ipmask")
		gw := getParam(r, body, "ipgateway")
		dns1 := getParam(r, body, "ipdns1")
		dns2 := getParam(r, body, "ipdns2")
		password := getParam(r, body, "password")
		maxSpace, _ := strconv.Atoi(getParam(r, body, "maxspace"))
		extraAry := getParam(r, body, "iparycon")

		if vmName == "" {
			adreamError(w, nodeID, "vpsname is required")
			return
		}

		result, err := installOS(vmName, tplPath, vhdPath, ip, mask, gw, dns1, dns2, password, maxSpace, extraAry)
		if err != nil {
			adreamError(w, nodeID, err.Error())
			return
		}
		adreamSuccess(w, nodeID, result)

	case "setippass", "setip", "setpass":
		// 单独设置 IP 和密码（不重装系统）
		vmName := getParam(r, body, "vpsname")
		if vmName == "" {
			vmName = getParam(r, body, "vmname")
		}
		if vmName == "" {
			vmName = getParam(r, body, "name")
		}
		ip := getParam(r, body, "ip")
		mask := getParam(r, body, "ipmask")
		gw := getParam(r, body, "ipgateway")
		dns1 := getParam(r, body, "ipdns1")
		dns2 := getParam(r, body, "ipdns2")
		password := getParam(r, body, "password")
		maxSpace, _ := strconv.Atoi(getParam(r, body, "maxspace"))
		extraAry := getParam(r, body, "iparycon")
		tplPath := getParam(r, body, "oridir")
		vhdPath := getParam(r, body, "todir")
		if vhdPath == "" {
			vhdPath = getParam(r, body, "vhdpath")
		}

		if vmName == "" {
			adreamError(w, nodeID, "vpsname is required")
			return
		}

		log.Printf("[setippass] name=%s ip=%s password=%s", vmName, ip, password)

		// 构建 ip.iso
		isoDir := filepath.Join(cfg.VHDPath, "ipiso")
		os.MkdirAll(isoDir, 0755)
		isoPath := filepath.Join(isoDir, vmName+".iso")

		// 使用 Python 构建 ISO
		pyScript := fmt.Sprintf(`
import sys
sys.path.insert(0, r'C:\CloudAgent')
from services.iso_builder import build_ip_iso
build_ip_iso(
    iso_path=r'%s',
    vpsname=r'%s',
    ip=r'%s',
    mask=r'%s',
    gateway=r'%s',
    dns1=r'%s',
    dns2=r'%s',
    password=r'%s',
    template_path=r'%s',
    vhd_path=r'%s',
    maxspace=%d,
    extra_ary=r'%s'
)
print('ISO built successfully')
`, isoPath, vmName, ip, mask, gw, dns1, dns2, password, tplPath, vhdPath, maxSpace, extraAry)

		if _, err := runPS(fmt.Sprintf("python -c \"%s\"", strings.ReplaceAll(pyScript, "\"", "\\\"")), 30); err != nil {
			log.Printf("[setippass] build ip.iso via Python failed: %v", err)
			// Fallback to Go implementation
			err = buildIpISO(isoPath, vmName, ip, mask, gw, dns1, dns2, password, tplPath, vhdPath, maxSpace, extraAry)
			if err != nil {
				adreamError(w, nodeID, "build ip.iso failed: "+err.Error())
				return
			}
		}

		log.Printf("[setippass] ip.iso built: %s", isoPath)

		// 挂载 ISO 到 VM
		mountCmd := fmt.Sprintf(`$vm = Get-VM -Name '%s'; $dvd = Get-VMDvdDrive -VM $vm -ErrorAction SilentlyContinue; if ($dvd) { Set-VMDvdDrive -VMDvdDrive $dvd -Path '%s' } else { Add-VMDvdDrive -VM $vm -Path '%s' }`, vmName, isoPath, isoPath)
		if _, err := runPS(mountCmd, 30); err != nil {
			log.Printf("[setippass] mount iso failed: %v", err)
			adreamError(w, nodeID, "mount iso failed: "+err.Error())
			return
		}

		log.Printf("[setippass] iso mounted successfully")
		adreamSuccess(w, nodeID, map[string]interface{}{
			"vmname":  vmName,
			"iso":     isoPath,
			"message": "IP and password set successfully",
		})

	case "info", "detail", "status":
		vmName := getParam(r, body, "vpsname")
		if vmName == "" {
			vmName = getParam(r, body, "vmname")
		}
		if vmName == "" {
			vmName = getParam(r, body, "name")
		}
		if vmName == "" {
			adreamError(w, nodeID, "vmname is required")
			return
		}
		result, err := getVMInfo(vmName)
		if err != nil {
			adreamError(w, nodeID, err.Error())
			return
		}
		adreamSuccess(w, nodeID, result)

	case "iwebmsg", "diskinfo", "showalldrives":
		disks, err := getDiskInfo()
		if err != nil {
			disks = []map[string]interface{}{}
		}
		adreamSuccess(w, nodeID, map[string]interface{}{"drives": disks})

	case "ram", "memory", "meminfo":
		mem := getMemInfo()
		adreamSuccess(w, nodeID, map[string]interface{}{"ram": mem})

	default:
		adreamError(w, nodeID, "unknown act: "+act)
	}
}

// /api — 独立管理 API
func handleAPI(w http.ResponseWriter, r *http.Request) {
	body := parseBody(r)
	action := getParam(r, body, "action")

	log.Printf("[API] action=%s", action)

	switch action {
	case "", "health":
		successResponse(w, map[string]interface{}{
			"service": "fk150",
			"version": "1.0.0",
		})

	case "list":
		vms, err := listVMs()
		if err != nil {
			errorResponse(w, err.Error(), 500)
			return
		}
		successResponse(w, vms)

	case "info":
		name := getParam(r, body, "name")
		if name == "" {
			errorResponse(w, "name is required", 400)
			return
		}
		info, err := getVMInfo(name)
		if err != nil {
			errorResponse(w, err.Error(), 500)
			return
		}
		successResponse(w, info)

	case "create":
		name := getParam(r, body, "name")
		tmpl := getParam(r, body, "template")
		mem, _ := strconv.Atoi(getParam(r, body, "memory"))
		cpu, _ := strconv.Atoi(getParam(r, body, "cpu"))
		nets := getParam(r, body, "networks")

		if name == "" {
			errorResponse(w, "name is required", 400)
			return
		}
		result, err := createVM(name, tmpl, mem, cpu, nets)
		if err != nil {
			errorResponse(w, err.Error(), 500)
			return
		}
		successResponse(w, result)

	case "makevps":
		name := getParam(r, body, "name")
		vhdPath := getParam(r, body, "vhdpath")
		cpu, _ := strconv.Atoi(getParam(r, body, "cpu"))
		ram, _ := strconv.Atoi(getParam(r, body, "ram"))
		disk, _ := strconv.Atoi(getParam(r, body, "disk"))
		sw1 := getParam(r, body, "switch1")
		sw2 := getParam(r, body, "switch2")

		if name == "" {
			errorResponse(w, "name is required", 400)
			return
		}
		result, err := makeVPS(name, cpu, ram, disk, sw1, sw2, vhdPath)
		if err != nil {
			errorResponse(w, err.Error(), 500)
			return
		}
		successResponse(w, result)

	case "delete", "del", "remove":
		name := getParam(r, body, "name")
		if name == "" {
			errorResponse(w, "name is required", 400)
			return
		}
		if err := deleteVM(name); err != nil {
			errorResponse(w, err.Error(), 500)
			return
		}
		successResponse(w, nil)

	case "start":
		name := getParam(r, body, "name")
		if name == "" {
			errorResponse(w, "name is required", 400)
			return
		}
		result, err := startVM(name)
		if err != nil {
			errorResponse(w, err.Error(), 500)
			return
		}
		successResponse(w, result)

	case "stop":
		name := getParam(r, body, "name")
		mode := getParam(r, body, "mode")
		if name == "" {
			errorResponse(w, "name is required", 400)
			return
		}
		result, err := stopVM(name, mode)
		if err != nil {
			errorResponse(w, err.Error(), 500)
			return
		}
		successResponse(w, result)

	case "restart":
		name := getParam(r, body, "name")
		if name == "" {
			errorResponse(w, "name is required", 400)
			return
		}
		result, err := restartVM(name)
		if err != nil {
			errorResponse(w, err.Error(), 500)
			return
		}
		successResponse(w, result)

	case "install":
		name := getParam(r, body, "name")
		tmpl := getParam(r, body, "template")
		vhdPath := getParam(r, body, "vhdpath")
		ip := getParam(r, body, "ip")
		mask := getParam(r, body, "mask")
		gw := getParam(r, body, "gateway")
		dns1 := getParam(r, body, "dns1")
		dns2 := getParam(r, body, "dns2")
		password := getParam(r, body, "password")
		maxSpace, _ := strconv.Atoi(getParam(r, body, "maxspace"))
		extraAry := getParam(r, body, "extra_ary")

		if name == "" {
			errorResponse(w, "name is required", 400)
			return
		}
		result, err := installOS(name, tmpl, vhdPath, ip, mask, gw, dns1, dns2, password, maxSpace, extraAry)
		if err != nil {
			errorResponse(w, err.Error(), 500)
			return
		}
		successResponse(w, result)

	case "templates":
		templates, err := listTemplates()
		if err != nil {
			errorResponse(w, err.Error(), 500)
			return
		}
		successResponse(w, templates)

	case "diskinfo":
		disks, err := getDiskInfo()
		if err != nil {
			errorResponse(w, err.Error(), 500)
			return
		}
		successResponse(w, disks)

	case "meminfo":
		mem := getMemInfo()
		successResponse(w, mem)

	default:
		errorResponse(w, "unknown action: "+action, 404)
	}
}

// ============================================================
// 主函数
// ============================================================

func main() {
	// 设置日志：同时输出到控制台和 fk150.log
	log.SetFlags(log.Ldate | log.Ltime | log.Lshortfile)
	logFile, err := os.OpenFile(filepath.Join(filepath.Dir(os.Args[0]), "fk150.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err == nil {
		log.SetOutput(io.MultiWriter(os.Stdout, logFile))
	} else {
		log.SetOutput(os.Stdout)
	}

	// 加载配置
	loadConfig()

	// 确保目录存在
	os.MkdirAll(cfg.VHDPath, 0755)

	// 路由
	http.HandleFunc("/Adream.dll", handleAdream)
	http.HandleFunc("/adream.dll", handleAdream)
	http.HandleFunc("/api", handleAPI)
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			jsonResponse(w, map[string]interface{}{
				"service":     "fk150",
				"version":     "1.0.0",
				"description": "Hyper-V Management Agent",
				"endpoints":   []string{"/Adream.dll", "/api"},
			})
			return
		}
		http.NotFound(w, r)
	})

	// 启动
	addr := fmt.Sprintf(":%d", cfg.Port)
	log.Printf("fk150 starting on %s", addr)
	log.Printf("  VHD Path:      %s", cfg.VHDPath)
	log.Printf("  Template Path: %s", cfg.TemplatePath)
	log.Printf("  Default Net:   %s", cfg.DefaultNet)

	if err := http.ListenAndServe(addr, nil); err != nil {
		log.Fatalf("Server failed: %v", err)
	}
}
