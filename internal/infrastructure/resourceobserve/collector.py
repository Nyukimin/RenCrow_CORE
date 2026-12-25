"""Read-only resource observation. No daemon, benchmark, scan, or audio/model load.

Run on demand from the Viewer adapter. Node addresses are supplied only by a
local owner-controlled config; no address, credential or raw command output is
returned. Missing metrics are null; timeouts are not proof of power-off.
"""
import base64
import concurrent.futures
import datetime
import json
import ipaddress
import math
import os
import pathlib
import re
import select
import shlex
import shutil
import socket
import stat
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

MIB=1048576
GIB=1073741824
MAX=1048576

def now():
    return datetime.datetime.now(datetime.timezone.utc).isoformat()

def command(args, timeout=4):
    # Do not accumulate arbitrary remote output or expose stderr. Kill only
    # our own read-only subprocess on deadline/output overflow.
    child=None
    try:
        child=subprocess.Popen(args,stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,stderr=subprocess.DEVNULL)
        deadline=time.monotonic()+timeout;data=bytearray();fd=child.stdout.fileno()
        while True:
            left=deadline-time.monotonic()
            if left<=0:raise subprocess.TimeoutExpired(args,timeout)
            ready,_,_=select.select([fd],[],[],left)
            if not ready:raise subprocess.TimeoutExpired(args,timeout)
            chunk=os.read(fd,min(65536,MAX+1-len(data)))
            if not chunk:break
            data.extend(chunk)
            if len(data)>MAX:raise ValueError('output budget')
        rc=child.wait(timeout=max(.01,deadline-time.monotonic()))
        return data.decode('utf-8','replace') if rc==0 else None
    except (OSError,ValueError,subprocess.TimeoutExpired):
        if child is not None:
            if child.poll() is None:child.kill()
            child.wait()
        return None
    finally:
        if child is not None and child.stdout:child.stdout.close()

def numeric(v):
    try:
        if isinstance(v,bool):return None
        x=float(v)
        return x if math.isfinite(x) and x>=0 else None
    except (ValueError,TypeError,OverflowError):
        return None

def unit(v, divisor):
    v=numeric(v)
    return v/divisor if v is not None else None

def summary(label, total=None, used=None, **fields):
    return dict(name=label,total_bytes=numeric(total),used_bytes=numeric(used),**fields)

def pci_identity(value):
    # PCI bus identity is an OS slot, not a serial/UUID.
    m=re.fullmatch(r'(?:[0-9a-fA-F]{4})?([0-9a-fA-F]{4}:[0-9a-fA-F]{2}:[0-9a-fA-F]{2}\.[0-7])',value or '')
    return 'pci-'+m[1].lower() if m else None

def nvidia():
    if not shutil.which('nvidia-smi'):return []
    prefix=['nvidia-smi']
    fmt='--format=csv,noheader,nounits'
    output=command(prefix+['--query-gpu=index,pci.bus_id,name,utilization.gpu,memory.used,memory.total,temperature.gpu,fan.speed',fmt],3)
    # Some older drivers may reject the optional fan query. Preserve previously
    # available GPU telemetry instead of dropping every GPU.
    legacy=False
    if output is None:
        legacy=True
        output=command(prefix+['--query-gpu=index,name,utilization.gpu,memory.used,memory.total,temperature.gpu',fmt],3)
    if not output:return []
    rows=[]
    for line in output.splitlines():
        f=[x.strip() for x in line.split(',')]
        if legacy and len(f)==6:f=[f[0],'',*f[1:],'']
        if len(f)==8 and f[0].isdigit():
            rows.append(dict(id=pci_identity(f[1]) or 'nvidia-index-'+f[0],name=f[2][:120],utilization_pct=numeric(f[3]),used_bytes=unit(f[4],1/MIB),total_bytes=unit(f[5],1/MIB),temperature_c=numeric(f[6]),fan_pct=numeric(f[7]),memory_kind='dedicated',source='nvidia-smi'))
    return rows

def sysfs_read(path):
    try:return path.read_text().strip()
    except OSError:return None

def linux_cpu_model():
    text=sysfs_read(pathlib.Path('/proc/cpuinfo')) or ''
    models=list(dict.fromkeys(m.strip() for m in re.findall(r'^(?:model name|Hardware|Model)\s*:\s*([^\r\n]+)',text,re.M)))
    return ' / '.join(models)[:120] or None

def link_speed(rows, base=pathlib.Path('/sys/class/net')):
    for row in rows:
        device=base/row['name']
        # Virtual adapters can expose fictitious nominal link speeds. Only
        # attach a physical-interface speed to this exact row.
        speed=numeric(sysfs_read(device/'speed')) if (device/'device').exists() else None
        row['link_speed_bps']=speed*1000000 if speed is not None and speed>0 else None
        if row['link_speed_bps'] is not None:row['link_speed_source']='Linux sysfs speed'
    return rows

def linux_fans(base=pathlib.Path('/sys/class/hwmon')):
    rows=[]
    for h in sorted(base.glob('hwmon*')):
        driver=sysfs_read(h/'name') or 'hwmon'
        for sensor in sorted(h.glob('fan*_input')):
            if not re.fullmatch(r'fan[0-9]+_input',sensor.name):continue
            rpm=numeric(sysfs_read(sensor))
            if rpm is None:continue
            tag=sysfs_read(sensor.with_name(sensor.name.replace('_input','_label'))) or sensor.stem
            rows.append(dict(id=h.name+'-'+sensor.stem,name=driver+' '+tag,rpm=rpm,source='Linux hwmon'))
    return rows

def linux_cpu():
    try:
        a=[int(x) for x in pathlib.Path('/proc/stat').read_text().splitlines()[0].split()[1:9]]
        return sum(a),a[3]+a[4]
    except (OSError,ValueError,IndexError):return None

def linux_nic():
    try:
        rows={}
        for line in pathlib.Path('/proc/net/dev').read_text().splitlines()[2:]:
            name,values=line.split(':',1);name=name.strip()
            if name!='lo' and re.fullmatch(r'[\w.:-]+',name):
                tokens=values.split();rows[name]=(int(tokens[0]),int(tokens[8]))
        return rows
    except (ValueError,OSError,IndexError):return {}

def rates(a,b,seconds):
    result=[]
    for name,(rx,tx) in b.items():
        old=a.get(name)
        if old is not None and rx>=old[0] and tx>=old[1] and seconds>0:
            result.append(dict(name=name,rx_bytes_s=(rx-old[0])/seconds,tx_bytes_s=(tx-old[1])/seconds))
    return result

def linux_disk():
    data={}
    try:
        for line in pathlib.Path('/proc/diskstats').read_text().splitlines():
            f=line.split()
            if len(f)<10 or not pathlib.Path('/sys/block',f[2],'queue/rotational').exists() or re.match(r'^(loop|ram|zram|dm-)',f[2]):continue
            data[f[2]]=(int(f[5])*512,int(f[9])*512)
    except (OSError,ValueError,IndexError):pass
    return data

def linux(temps=True):
    cpu0=linux_cpu();nic0=linux_nic();disk0=linux_disk();t0=time.monotonic();time.sleep(.7)
    cpu1=linux_cpu();nic1=linux_nic();disk1=linux_disk();elapsed=time.monotonic()-t0
    c=None
    if cpu0 and cpu1 and cpu1[0]>cpu0[0]:c=100*(1-(cpu1[1]-cpu0[1])/(cpu1[0]-cpu0[0]))
    mem={}
    try:
        for line in pathlib.Path('/proc/meminfo').read_text().splitlines():
            m=re.match(r'^(MemTotal|MemAvailable):\s+(\d+) kB$',line)
            if m:mem[m[1]]=int(m[2])*1024
    except OSError:pass
    total=mem.get('MemTotal');avail=mem.get('MemAvailable')
    gpus=nvidia()
    read=sysfs_read
    for card in pathlib.Path('/sys/class/drm').glob('card[0-9]*'):
        if not re.fullmatch(r'card\d+',card.name):continue
        dev=card/'device'
        vendor=read(dev/'vendor')
        if vendor not in ('0x1002','0x8086'):continue
        gpu=dict(id=pci_identity(dev.resolve().name) or 'drm-'+card.name,name=('AMD' if vendor=='0x1002' else 'Intel')+' '+card.name,utilization_pct=numeric(read(dev/'gpu_busy_percent')),used_bytes=numeric(read(dev/'mem_info_vram_used')),total_bytes=numeric(read(dev/'mem_info_vram_total')),temperature_c=None,memory_kind='dedicated' if vendor=='0x1002' else 'shared',source='Linux sysfs')
        for h in (dev/'hwmon').glob('hwmon*'):
            for sensor in sorted(h.glob('temp*_input')):
                tag=read(sensor.with_name(sensor.name.replace('_input','_label')))
                if tag in ('edge','GPU','gpu') or (tag is None and sensor.name=='temp1_input'):
                    gpu['temperature_c']=unit(read(sensor),1000);break
            if gpu['temperature_c'] is not None:break
        gpus.append(gpu)
    temps=[]
    for h in pathlib.Path('/sys/class/hwmon').glob('hwmon*'):
        driver=read(h/'name')
        if driver not in ('coretemp','k10temp','zenpower','cpu_thermal'):continue
        for sensor in sorted(h.glob('temp*_input')):
            label=read(sensor.with_name(sensor.name.replace('_input','_label'))) or sensor.stem
            if driver!='nvme' and label not in ('Package id 0','Package id 1','Tctl','Tdie','temp1_input'):continue
            if driver=='nvme' and label not in ('Composite','temp1_input'):continue
            v=unit(read(sensor),1000)
            if v is not None and v<=150:temps.append({'name':driver+' '+label,'kind':'ssd' if driver=='nvme' else 'cpu','temperature_c':v})
    disks=[]
    disk_rates={x['name']:x for x in rates(disk0,disk1,elapsed)}
    for name in sorted(disk1):
        x=disk_rates.get(name,{})
        d=pathlib.Path('/sys/block',name)
        rotational=read(d/'queue/rotational');size=numeric(read(d/'size'))
        if name.startswith('md'):kind='RAID logical'
        else:kind='NVMe' if name.startswith('nvme') else 'HDD' if rotational=='1' else 'SSD' if rotational=='0' else 'unknown'
        temperature=None
        model=read(d/'device'/'model')
        for h in (d/'device'/'hwmon').glob('hwmon*') if temps else ():
            driver=read(h/'name')
            if driver not in ('drivetemp','nvme'):continue
            # Do not query a sleeping/idle HDD through drivetemp. Existing
            # OS counters must have proved I/O in this sample; no SMART CLI.
            if driver=='drivetemp' and not ((x.get('rx_bytes_s') or 0)>0 or (x.get('tx_bytes_s') or 0)>0):continue
            temperature=unit(read(h/'temp1_input'),1000)
            if temperature is not None:break
        disks.append(dict(name=name,kind=kind,model=model,total_bytes=size*512 if size is not None else None,used_bytes=None,available_bytes=None,read_bytes_s=x.get('rx_bytes_s'),write_bytes_s=x.get('tx_bytes_s'),temperature_c=temperature))
    volumes=[]
    out=command(['lsblk','-J','-b','-o','NAME,TYPE,SIZE,TRAN,ROTA,FSTYPE,FSSIZE,FSAVAIL,FSUSED,UUID,MAJ:MIN,MOUNTPOINTS'],5)
    if out:
        seen=set();device_info={}
        def visit(x):
            name=x.get('name')
            if x.get('type')=='disk' and isinstance(name,str):device_info[name]=x
            mounts=x.get('mountpoints') or []
            if isinstance(mounts,str):mounts=[mounts]
            total=numeric(x.get('fssize'));used=numeric(x.get('fsused'));avail=numeric(x.get('fsavail'))
            ident=x.get('uuid') or x.get('maj:min')
            if ident and ident not in seen and x.get('type') not in ('loop','rom') and x.get('fstype')!='squashfs' and any(mounts) and total is not None and used is not None:
                seen.add(ident)
                volumes.append(summary(name,total,used,available_bytes=avail,source='lsblk filesystem; 重複除外'))
            for child in x.get('children') or []:visit(child)
        try:
            for x in json.loads(out).get('blockdevices',[]):visit(x)
            known={disk['name'] for disk in disks}
            for name,info in sorted(device_info.items()):
                if name in known or not re.fullmatch(r'[\w.:-]+',name):continue
                d=pathlib.Path('/sys/block',name);size=numeric(info.get('size'));rotational=info.get('rota')
                kind='NVMe' if name.startswith('nvme') else 'HDD' if rotational in (1,True,'1') else 'SSD' if rotational in (0,False,'0') else 'unknown'
                disks.append(dict(name=name,kind=kind,model=read(d/'device'/'model'),total_bytes=size,used_bytes=None,available_bytes=None,read_bytes_s=None,write_bytes_s=None,temperature_c=None))
            for disk in disks:
                info=device_info.get(disk['name'],{})
                if info.get('tran'):disk['bus']=str(info['tran'])
        except (ValueError,TypeError,AttributeError):pass
    if not volumes:
        # Fallback to local system FS only. Never inspect network mounts.
        info=os.statvfs('/')
        volumes.append(summary('システム /',info.f_blocks*info.f_frsize,(info.f_blocks-info.f_bfree)*info.f_frsize,available_bytes=info.f_bavail*info.f_frsize,source='statvfs（その他未取得）'))
    return dict(cpu_pct=c,cpu_model=linux_cpu_model(),fans=linux_fans(),disk_inventory='partial',memory=summary('RAM',total,total-avail if total is not None and avail is not None else None,definition='MemTotal - MemAvailable'),gpus=gpus,temperatures=temps,disks=disks,volumes=volumes,network=link_speed(rates(nic0,nic1,elapsed)),source='Linux /proc・/sys',sample_seconds=elapsed)

def mac_nic():
    out=command(['/usr/sbin/netstat','-ibn'])
    rows={}
    for line in (out or '').splitlines():
        x=line.split()
        if len(x)>=10 and re.fullmatch(r'en\d+',x[0]) and re.fullmatch(r'<Link#\d+>',x[2]):
            try:rows[x[0]]=(int(x[6]),int(x[9]))
            except ValueError:pass
    return rows

def mac_link_speeds(rows, text):
    links={};active=set();name=None
    for line in (text or '').splitlines():
        m=re.match(r'^([a-zA-Z0-9_]+): flags=',line)
        if m:name=m[1]
        if not name:continue
        if re.match(r'^\s*status:\s+active\s*$',line):active.add(name)
        # Match real negotiated wired media, not capabilities or the literal
        # "autoselect" of a Wi-Fi NIC. No active network packet is sent.
        m=re.match(r'^\s*media:.*?\(([0-9]+(?:\.[0-9]+)?)(G?)base[-A-Za-z0-9]+\b',line,re.I)
        if m:
            n=numeric(m[1])
            if n is not None and n>0:links[name]=n*(1000000000 if m[2].lower()=='g' else 1000000)
    for row in rows:
        row['link_speed_bps']=links.get(row['name']) if row['name'] in active else None
        if row['link_speed_bps'] is not None:row['link_speed_source']='macOS ifconfig negotiated media'
    return rows

def human_bytes(v):
    m=re.fullmatch(r'([\d.]+)([KMGT])',v)
    return float(m[1])*1024**('KMGT'.index(m[2])+1) if m else None

def mac():
    nic0=mac_nic();t0=time.monotonic()
    text=command(['/usr/bin/top','-l','2','-s','1','-n','0'],5) or ''
    nic1=mac_nic();elapsed=time.monotonic()-t0
    cpu=re.findall(r'CPU usage:.*?([\d.]+)% idle',text)
    physical=re.findall(r'PhysMem: ([\d.]+[KMGT]) used.*?([\d.]+[KMGT]) unused',text)
    total=numeric((command(['/usr/sbin/sysctl','-n','hw.memsize']) or '').strip())
    used=human_bytes(physical[-1][0]) if physical else None
    volumes=[]
    out=command(['/bin/df','-k','/System/Volumes/Data'],3)
    if out:
        f=out.splitlines()[-1].split()
        if len(f)>3 and f[1].isdigit() and f[2].isdigit():
            volumes.append(summary('内蔵 APFS Data',int(f[1])*1024,int(f[2])*1024,available_bytes=int(f[3])*1024 if f[3].isdigit() else None,source='df; APFS共有容量'))
    disks=[]
    # disk0 is the Mac internal store; don't query unrelated external volumes.
    meta=command(['/usr/sbin/diskutil','info','-plist','disk0'],3)
    if meta:
        try:
            import plistlib
            q=plistlib.loads(meta.encode());internal=q.get('Internal') is True
            if internal:
                disks.append(dict(name='内蔵 disk0',kind='SSD' if q.get('SolidState') is True else 'HDD' if q.get('SolidState') is False else 'unknown',total_bytes=numeric(q.get('TotalSize')),read_bytes_s=None,write_bytes_s=None,combined_bytes_s=None))
        except (ValueError,TypeError):pass
    if disks:
        out=command(['/usr/sbin/iostat','-d','-I','-w','1','-c','2','disk0'],4)
        if out:
            values=out.splitlines()[-1].split()
            if len(values)==3:disks[0]['combined_bytes_s']=unit(values[-1],1/MIB)
    pressure=command(['/usr/bin/memory_pressure','-Q'],2) or ''
    free=re.search(r'System-wide memory free percentage: (\d+)%',pressure)
    # Integrated Apple GPU uses shared RAM (not separate VRAM).
    model=command(['/usr/sbin/sysctl','-n','machdep.cpu.brand_string'],2)
    gpus=[dict(id='soc-gpu0',name=(model or 'Apple GPU').strip()[:80]+' GPU',utilization_pct=None,used_bytes=None,total_bytes=None,temperature_c=None,memory_kind='shared',source='unified memory; GPU専用値未取得')] if 'arm64'==os.uname().machine else nvidia()
    if gpus and os.uname().machine=='arm64':
        out=command(['/usr/sbin/ioreg','-a','-r','-c','IOAccelerator','-d','1'],3)
        if out:
            try:
                import plistlib
                x=plistlib.loads(out.encode())
                if len(x)==1 and isinstance(x[0].get('PerformanceStatistics'),dict):
                    v=x[0]['PerformanceStatistics']
                    util=numeric(v.get('Device Utilization %'))
                    if util is not None and util<=100:gpus[0]['utilization_pct']=util
                    gpus[0]['used_bytes']=numeric(v.get('In use system memory'))
                    gpus[0]['source']='IOAccelerator・GPU共有RAM（総RAMに含まれる）'
            except (ValueError,TypeError,AttributeError):pass
    return dict(cpu_pct=100-float(cpu[-1]) if cpu else None,cpu_model=(model or '').strip() or None,fans=[],disk_inventory='partial',memory=summary('RAM',total,used,definition='top PhysMem used（丸め値・再利用可能キャッシュ含む）',pressure_free_pct=float(free[1]) if free else None),gpus=gpus,temperatures=[],disks=disks,volumes=volumes,network=mac_link_speeds(rates(nic0,nic1,elapsed),command(['/sbin/ifconfig'],2)),source='macOS top・df・iostat・netstat',sample_seconds=elapsed)

# Fixed, noninteractive read-only PowerShell. No elevated privilege, no process
# or command line listing, no serial numbers, no volume labels or user paths.
WINDOWS=r"""
$ErrorActionPreference='SilentlyContinue';$ProgressPreference='SilentlyContinue';[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false)
$c=Get-CimInstance Win32_PerfFormattedData_PerfOS_Processor -Filter "Name='_Total'";$o=Get-CimInstance Win32_OperatingSystem;$cpumodel=((Get-CimInstance Win32_Processor|% Name)|Sort-Object -Unique) -join ' / '
$d=@();$v=@(Get-CimInstance Win32_LogicalDisk -Filter 'DriveType=3'|%{@{name=$_.DeviceID;total_bytes=$_.Size;used_bytes=($_.Size-$_.FreeSpace);available_bytes=$_.FreeSpace;source='Windows'}})
$net=@(Get-CimInstance Win32_PerfFormattedData_Tcpip_NetworkInterface|%{@{name=$_.Name;rx_bytes_s=$_.BytesReceivedPersec;tx_bytes_s=$_.BytesSentPersec;link_speed_bps=if($_.CurrentBandwidth -gt 0){$_.CurrentBandwidth};link_speed_source=if($_.CurrentBandwidth -gt 0){'Windows Perf NetworkInterface CurrentBandwidth'}}})
$g=@();$nv=Get-Command nvidia-smi
if($nv){& $nv.Source --query-gpu=index,pci.bus_id,name,utilization.gpu,memory.used,memory.total,temperature.gpu,fan.speed --format=csv,noheader,nounits 2>$null|%{$a=$_ -split ',\s*';if($a.Count -eq 8 -and $a[0] -match '^\d+$'){$g+=@{id=if($a[1] -match '^(?:[0-9A-Fa-f]{4})?([0-9A-Fa-f]{4}:[0-9A-Fa-f]{2}:[0-9A-Fa-f]{2}\.[0-7])$'){'pci-'+$Matches[1].ToLowerInvariant()}else{'nvidia-index-'+$a[0]};name=$a[2];utilization_pct=$a[3];used_bytes=if($a[4] -match '^\d+$'){[double]$a[4]*1MB};total_bytes=if($a[5] -match '^\d+$'){[double]$a[5]*1MB};temperature_c=$a[6];fan_pct=$a[7];memory_kind='dedicated';source='nvidia-smi'}}}}
if($nv -and $g.Count -eq 0){& $nv.Source --query-gpu=index,name,utilization.gpu,memory.used,memory.total,temperature.gpu --format=csv,noheader,nounits 2>$null|%{$a=$_ -split ',\s*';if($a.Count -eq 6 -and $a[0] -match '^\d+$'){$g+=@{id='nvidia-index-'+$a[0];name=$a[1];utilization_pct=$a[2];used_bytes=if($a[3] -match '^\d+$'){[double]$a[3]*1MB};total_bytes=if($a[4] -match '^\d+$'){[double]$a[4]*1MB};temperature_c=$a[5];fan_pct=$null;memory_kind='dedicated';source='nvidia-smi'}}}}

Get-CimInstance Win32_VideoController|? Name -NotMatch 'NVIDIA|Remote Display|Microsoft Basic'|%{$g+=@{id=if($_.DeviceID -match '^VideoController[0-9]+$'){'cim-'+$_.DeviceID};name=$_.Name;memory_kind='unknown';source='CIM'}}
@{cpu_pct=$c.PercentProcessorTime;cpu_model=$cpumodel;fans=@();disk_inventory='unknown';memory=@{name='RAM';total_bytes=if($o){$o.TotalVisibleMemorySize*1024};used_bytes=if($o){($o.TotalVisibleMemorySize-$o.FreePhysicalMemory)*1024};definition='TotalVisibleMemorySize - FreePhysicalMemory'};gpus=$g;disks=$d;volumes=$v;network=$net;temperatures=@();source='Windows CIM・Storage・nvidia-smi'}|ConvertTo-Json -Depth 6 -Compress
"""


WINDOWS_FAST=r"""
$ErrorActionPreference='SilentlyContinue';$ProgressPreference='SilentlyContinue';[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false)
$c=Get-CimInstance Win32_PerfFormattedData_PerfOS_Processor -Filter "Name='_Total'";$o=Get-CimInstance Win32_OperatingSystem;$cpumodel=((Get-CimInstance Win32_Processor|% Name)|Sort-Object -Unique) -join ' / '
$v=@(Get-CimInstance Win32_LogicalDisk -Filter 'DriveType=3'|%{@{name=$_.DeviceID;total_bytes=$_.Size;used_bytes=($_.Size-$_.FreeSpace);available_bytes=$_.FreeSpace;source='Windows'}})
$n=@(Get-CimInstance Win32_PerfFormattedData_Tcpip_NetworkInterface|%{@{name=$_.Name;rx_bytes_s=$_.BytesReceivedPersec;tx_bytes_s=$_.BytesSentPersec;link_speed_bps=if($_.CurrentBandwidth -gt 0){$_.CurrentBandwidth};link_speed_source=if($_.CurrentBandwidth -gt 0){'Windows Perf NetworkInterface CurrentBandwidth'}}})
$g=@(Get-CimInstance Win32_VideoController|? Name -NotMatch 'Remote Display|Microsoft Basic'|%{@{id=if($_.DeviceID -match '^VideoController[0-9]+$'){'cim-'+$_.DeviceID};name=$_.Name;memory_kind='unknown';source='CIM'}})
@{cpu_pct=$c.PercentProcessorTime;cpu_model=$cpumodel;fans=@();disk_inventory='unknown';memory=@{name='RAM';total_bytes=if($o){$o.TotalVisibleMemorySize*1024};used_bytes=if($o){($o.TotalVisibleMemorySize-$o.FreePhysicalMemory)*1024};definition='TotalVisibleMemorySize - FreePhysicalMemory'};gpus=$g;disks=@();volumes=$v;network=$n;temperatures=@();source='Windows CIM（物理ストレージ未取得）'}|ConvertTo-Json -Depth 6 -Compress
"""


# Exact identity matches are computed on the observed Windows host. Neither
# serial strings, UniqueIds nor device paths leave the host. The controller
# independently rejects conflicting candidates and duplicate OS disk numbers.
WINDOWS_STORAGE=r"""
$ErrorActionPreference='SilentlyContinue';$ProgressPreference='SilentlyContinue';[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false)
$p=@();$pOK=$false;try{$p=@(Get-PhysicalDisk -ErrorAction Stop);$pOK=$true}catch{};$d=@(Get-Disk);$w=@(Get-CimInstance Win32_DiskDrive);$f=@(Get-CimInstance Win32_PerfFormattedData_PerfDisk_PhysicalDisk|? Name -ne '_Total');$pt=@(Get-Partition)
function v($x){if($null -eq $x){return ''};([string]$x).Trim()}
function valid($x){$x -and $x.Length -ge 4 -and $x -notmatch '^(0+|f+|unknown|none|n/a|default|1234567890*|(.)\2+)$'}
$physical=@(foreach($x in $p){
 $hits=@();$u=v $x.UniqueId;$s=v $x.SerialNumber
 if(valid $u){$aa=@($p|? {(v $_.UniqueId) -ceq $u});$bb=@($d|? {(v $_.UniqueId) -ceq $u});if($aa.Count -eq 1 -and $bb.Count -eq 1 -and $bb[0].Size -eq $x.Size){$hits+=@{n=$bb[0].Number;m='unique-id'}}}
 if(valid $s){$aa=@($p|? {(v $_.SerialNumber) -ceq $s});$bb=@($d|? {(v $_.SerialNumber) -ceq $s});$cc=@($w|? {(v $_.SerialNumber) -ceq $s})
 if($aa.Count -eq 1 -and $bb.Count -eq 1 -and $bb[0].Size -eq $x.Size){$hits+=@{n=$bb[0].Number;m='unique-serial-storage'}}
 if($aa.Count -eq 1 -and $cc.Count -eq 1 -and $cc[0].DeviceID -ieq ('\\.\PHYSICALDRIVE'+$cc[0].Index)){$q=@($d|? Number -eq $cc[0].Index);if($q.Count -eq 1 -and $q[0].Size -eq $x.Size){$hits+=@{n=$q[0].Number;m='unique-serial-win32-index'}}}}
 @{name=('Physical '+$x.DeviceId);model=[string]$x.FriendlyName;kind=[string]$x.MediaType;bus=[string]$x.BusType;total_bytes=$x.Size;health=[string]$x.HealthStatus;candidates=@($hits)}
})
$os=@(foreach($x in $d){$n=$x.Number;$ww=@($w|? {$_.Index -eq $n -and $_.DeviceID -ieq ('\\.\PHYSICALDRIVE'+$n)});$ff=@($f|? Name -match ('^'+$n+'( |$)'));$r=$null;$wr=$null
if($ww.Count -eq 1 -and $ff.Count -eq 1){$r=$ff[0].DiskReadBytesPersec;$wr=$ff[0].DiskWriteBytesPersec}
@{number=$n;canonical_win32=($ww.Count -eq 1);counter_count=$ff.Count;size=$x.Size;model=[string]$x.FriendlyName;bus=[string]$x.BusType;read_bytes_s=$r;write_bytes_s=$wr}
})
$vol=@(Get-CimInstance Win32_LogicalDisk -Filter 'DriveType=3'|%{$x=$_;$q=@($pt|? DriveLetter -eq $x.DeviceID.Substring(0,1));@{name=$x.DeviceID;total_bytes=$x.Size;used_bytes=($x.Size-$x.FreeSpace);available_bytes=$x.FreeSpace;device=if($q.Count -eq 1){'OS Disk '+$q[0].DiskNumber}else{$null};source='Windows'}})
@{physical=$physical;physical_inventory_verified=$pOK;os_disks=$os;volumes=$vol;sampled_at=[DateTimeOffset]::UtcNow.ToString('o')}|ConvertTo-Json -Depth 6 -Compress
"""

def match_windows_storage(payload):
    """Use only remote-proven candidates, never order, model or capacity alone."""
    if not isinstance(payload,dict):return None
    physical=payload.get('physical') or [];osdisks=payload.get('os_disks') or []
    if not isinstance(physical,list) or not isinstance(osdisks,list):return None
    osmap={}
    for x in osdisks:
        if not isinstance(x,dict) or not isinstance(x.get('number'),int) or isinstance(x.get('number'),bool) or x['number']<0:continue
        osmap.setdefault(x['number'],[]).append(x)
    methodset={'unique-id','unique-serial-storage','unique-serial-win32-index'}
    def proposed(x):
        hits=x.get('candidates') or []
        good={h['n'] for h in hits if isinstance(h,dict) and isinstance(h.get('n'),int) and not isinstance(h['n'],bool) and h.get('m') in methodset}
        if len(good)!=1:return None
        n=next(iter(good));osrow=osmap.get(n,[])
        if len(osrow)!=1 or osrow[0].get('canonical_win32') is not True or numeric(x.get('total_bytes'))!=numeric(osrow[0].get('size')) or numeric(x.get('total_bytes')) is None:return None
        return n
    d=[x for x in physical if isinstance(x,dict)]
    plans=[proposed(x) for x in d]
    sample=payload.get('sampled_at')
    result=[];consumed=set()
    def io(row,entry):
        if entry.get('canonical_win32') is True and entry.get('counter_count')==1:
            row['read_bytes_s']=numeric(entry.get('read_bytes_s'));row['write_bytes_s']=numeric(entry.get('write_bytes_s'));row['io_sampled_at']=sample
    for x,n in zip(d,plans):
        row={k:x[k] for k in ('name','model','kind','bus','total_bytes','health') if k in x}
        if (row.get('bus') or '').lower()=='nvme':row['kind']='NVMe'
        row['mapping']='I/O対応未確定'
        row['read_bytes_s']=None;row['write_bytes_s']=None
        if n is not None and plans.count(n)==1:
            row['mapping']='OS Disk '+str(n)+'（一意識別照合）';io(row,osmap[n][0]);consumed.add(n)
        result.append(row)
    # Every remaining unique canonical OS physical counter has its own row.
    # It is not another physical capacity entry; never sum it with the above.
    for n,entries in sorted(osmap.items()):
        if n in consumed or len(entries)!=1:continue
        x=entries[0]
        row={'name':'OS Disk '+str(n),'kind':'I/O counter','model':x.get('model'),'bus':x.get('bus'),'mapping':'物理センサーとの対応未確定','read_bytes_s':None,'write_bytes_s':None}
        io(row,x);result.append(row)
    return {'disks':result,'volumes':payload.get('volumes') or [],'disk_inventory':'complete' if payload.get('physical_inventory_verified') is True else 'partial'}

WINDOWS_DISK_TEMP=r"""
$ErrorActionPreference='SilentlyContinue';$ProgressPreference='SilentlyContinue';[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false)
$rows=@(Get-PhysicalDisk|%{$x=$_;$r=Get-StorageReliabilityCounter -PhysicalDisk $x -ErrorAction SilentlyContinue;if($r -and $r.Temperature -gt 0){@{name=('Physical '+$x.DeviceId);model=[string]$x.FriendlyName;total_bytes=$x.Size;bus=[string]$x.BusType;temperature_c=$r.Temperature;temperature_sampled_at=[DateTimeOffset]::UtcNow.ToString('o')}}})
ConvertTo-Json -InputObject @($rows) -Compress
"""


def observed_model_name(props):
    # Only explicit model labels or recognized model-file basenames are
    # shown; the server filesystem path and arbitrary JSON never leave it.
    if not isinstance(props,dict):return None
    for key in ('model_alias','model_name'):
        v=props.get(key)
        if isinstance(v,str) and 0<len(v)<=120 and not any(c in v for c in ('/',chr(92),':')) and all(c.isprintable() for c in v):return v
    v=props.get('model_path')
    if isinstance(v,str) and len(v)<=4096:
        v=v.replace(chr(92),'/').rsplit('/',1)[-1]
        if 0<len(v)<=120 and v.lower().endswith(('.gguf','.safetensors')) and all(c.isprintable() for c in v):return v
    return None

def read_llm(model):
    result=dict(name=model['name'],status='未取得',decode_tps=None,prefill_tps=None,decode_tps_engine=None,prefill_tps_engine=None,request_count=None,engine='',observed_model='',model_sampled_at='',source='既存 /metrics',sampled_at=now(),basis=None)
    # Only this operator-supplied origin and fixed GET paths. Disallow redirects.
    u=urllib.parse.urlsplit(model['origin'])
    try:
        addr=ipaddress.ip_address(u.hostname or '')
        lan=addr.is_loopback or (addr.version==4 and any(addr in ipaddress.ip_network(block) for block in ('10.0.0.0/8','172.16.0.0/12','192.168.0.0/16')))
        if not lan or u.scheme not in ('http','https') or not u.port or u.username or u.password or u.query or u.fragment or u.path not in ('','/'):return result
    except ValueError:return result
    class NoRedirect(urllib.request.HTTPRedirectHandler):
        def redirect_request(self,*args,**kwargs):return None
    opener=urllib.request.build_opener(urllib.request.ProxyHandler({}),NoRedirect)
    base=model['origin'].rstrip('/')
    try:
        with opener.open(base+'/metrics',timeout=2) as reply:
            s=reply.read(MAX+1)
            if len(s)>MAX:return result
        m={}
        for line in s.decode('utf-8','replace').splitlines():
            a=re.fullmatch(r'(llamacpp:[A-Za-z0-9_]+)\s+([-+\d.eE]+)',line)
            if a:m[a[1]]=numeric(a[2])
        if m:result['engine']='llama.cpp'
        busy=m.get('llamacpp:requests_processing')
        if busy is not None and busy.is_integer():
            result['request_count']=busy
            result['status']='生成中' if busy>0 else '待機中'
        else:result['status']='稼働確認'
        # llama.cpp exposes engine-wide gauges and cumulative counters. Their
        # output does not certify a single request's instantaneous decode rate.
        # Keep request-specific fields absent rather than mislabelling a gauge.
        for name,numerator,denominator,gauge in (
          ('decode_tps','tokens_predicted_total','tokens_predicted_seconds_total','predicted_tokens_seconds'),
          ('prefill_tps','prompt_tokens_total','prompt_seconds_total','prompt_tokens_seconds')):
            g=m.get('llamacpp:'+gauge)
            if busy is not None and busy>0 and g is not None:
                result[name+'_engine']=g
                result['basis']='エンジン集約実測（要求別・瞬時速度未確認）'
            n=m.get('llamacpp:'+numerator);d=m.get('llamacpp:'+denominator)
            if n is not None and d is not None and d>0:result[name+'_lifetime']=n/d
        if result['basis'] is None and any(result.get(x+'_lifetime') is not None for x in ('decode_tps','prefill_tps')):result['basis']='起動後累積実測（現在値とは別）'
    except (OSError,ValueError):
        pass
    # These are the existing fixed read-only endpoints. Fetch /props for a
    # model identity and sleep state only, never a generation endpoint.
    result['sampled_at']=now()
    if result['engine']=='llama.cpp' or result['status']=='未取得':
        try:
            with opener.open(base+'/props',timeout=2) as reply:x=json.loads(reply.read(MAX+1))
            if isinstance(x,dict):
                if isinstance(x.get('default_generation_settings'),dict) and isinstance(x.get('total_slots'),int):result['engine']='llama.cpp'
                sleeping=x.get('is_sleeping',x.get('sleeping')) is True
                if result['status']=='未取得':result['status']='休止中' if sleeping else '稼働・TPS未取得';result['source']='既存 /props';result['sampled_at']=now()
                elif sleeping:
                    if result['request_count'] is not None and result['request_count']>0:result['status']='状態不整合・未取得'
                    else:result['status']='休止中'
                    result['decode_tps_engine']=None;result['prefill_tps_engine']=None
                observed=observed_model_name(x)
                if observed:result['observed_model']=observed;result['model_sampled_at']=now()
        except (OSError,ValueError):
            if result['status']=='未取得':result['status']='接続不可・稼働不明';result['sampled_at']=now()
    return result

def valid_alias(s):
    return isinstance(s,str) and re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9_.-]{0,63}',s) is not None

def validate_config(config):
    if not isinstance(config,dict) or 'nodes' not in config or set(config)-{'nodes','warnings'} or not isinstance(config['nodes'],list) or len(config['nodes'])>32:raise ValueError('invalid configuration')
    ids=set()
    for n in config['nodes']:
        if not isinstance(n,dict) or set(n)-{'id','kind','host','llms'} or not valid_alias(n.get('id')) or n['id'] in ids:raise ValueError('invalid node')
        ids.add(n['id'])
        kind=n.get('kind')
        if kind not in ('unregistered','host-key-unconfirmed','local-mac','local-linux','ssh-linux','ssh-windows','ssh-mac'):raise ValueError('invalid node kind')
        if kind.startswith('ssh-') and not valid_alias(n.get('host')):raise ValueError('invalid SSH alias')
        if not kind.startswith('ssh-') and 'host' in n:raise ValueError('unneeded SSH alias')
        if not isinstance(n.get('llms',[]),list) or len(n.get('llms',[]))>12:raise ValueError('invalid models')
        for m in n.get('llms',[]):
            if not isinstance(m,dict) or set(m)!={'name','origin'} or not isinstance(m['name'],str) or len(m['name'])>120 or not isinstance(m['origin'],str) or len(m['origin'])>256:raise ValueError('invalid model')
    warnings=config.get('warnings',[])
    if not isinstance(warnings,list) or len(warnings)>128:raise ValueError('invalid warning thresholds')
    seen=set()
    for w in warnings:
        if not isinstance(w,dict) or set(w)-{'node_id','metric','device_id','warn','critical'} or not {'node_id','metric','warn','critical'}<=set(w):raise ValueError('invalid warning threshold')
        metric=w['metric'];node=w['node_id'];device=w.get('device_id','')
        if not isinstance(node,str) or node not in ids or not isinstance(metric,str) or metric not in ('cpu_temp','gpu_temp','disk_temp','cpu','gpu','ram','vram'):raise ValueError('invalid warning threshold target')
        if not isinstance(device,str) or len(device)>120 or any(not c.isprintable() for c in device):raise ValueError('invalid warning device')
        low=w['warn'];high=w['critical'];limit=200 if metric.endswith('_temp') else 100
        if type(low) not in (int,float) or type(high) not in (int,float) or numeric(low) is None or numeric(high) is None or not 0<=low<high<=limit:raise ValueError('invalid warning threshold range')
        key=(node,metric,device)
        if key in seen:raise ValueError('duplicate warning threshold')
        seen.add(key)
    return config

def label(v):
    if not isinstance(v,str):return None
    return ''.join(c for c in v if c.isprintable())[:120]

def project_observation(obs):
    # Untrusted remote command stdout is a closed projection, never a raw relay.
    if not isinstance(obs,dict):return None
    def fields(value,text_keys,num_keys):
        if not isinstance(value,dict):return {}
        return {**{k:label(value.get(k)) for k in text_keys if k in value},**{k:numeric(value.get(k)) for k in num_keys if k in value}}
    result=fields(obs,['source','cpu_model','disk_inventory'],['cpu_pct','sample_seconds','rtt_ms','loss_pct'])
    result['memory']=fields(obs.get('memory'),['name','definition'],['total_bytes','used_bytes','pressure_free_pct']) or None
    schemas={
        'gpus':(['id','name','memory_kind','source'],['utilization_pct','used_bytes','total_bytes','temperature_c','fan_pct']),
        'fans':(['id','name','source'],['rpm']),
        'temperatures':(['name','kind'],['temperature_c']),
        'disks':(['name','model','kind','bus','mapping','health','io_sampled_at'],['total_bytes','read_bytes_s','write_bytes_s','combined_bytes_s','temperature_c','used_bytes','available_bytes']),
        'volumes':(['name','source','device'],['total_bytes','used_bytes','available_bytes']),
        'network':(['name','link_speed_source'],['rx_bytes_s','tx_bytes_s','link_speed_bps']),
    }
    for k,(texts,numbers) in schemas.items():
        values=obs.get(k)
        result[k]=[fields(v,texts,numbers) for v in values[:64] if isinstance(v,dict)] if isinstance(values,list) else []
    if not result.get('source') or not (result.get('cpu_pct') is not None or result['memory'] or any(result[k] for k in schemas)):return None
    for g in result['gpus']:
        if (g.get('utilization_pct') or 0)>100:g['utilization_pct']=None
        if (g.get('fan_pct') or 0)>100:g['fan_pct']=None
    for nic in result['network']:
        if nic.get('link_speed_bps')==0:nic['link_speed_bps']=None
    if result.get('disk_inventory') not in ('complete','partial','unknown'):result['disk_inventory']='unknown'
    if (result.get('loss_pct') or 0)>100:result['loss_pct']=None
    if (result.get('cpu_pct') or 0)>100:result['cpu_pct']=None
    return result

def ssh_args(host,remote):
    return ['/usr/bin/ssh','-n','-o','BatchMode=yes','-o','StrictHostKeyChecking=yes','-o','UpdateHostKeys=no','-o','ConnectTimeout=2','-o','ConnectionAttempts=1','-o','ServerAliveInterval=2','-o','ServerAliveCountMax=1','-o','ClearAllForwardings=yes','-o','ForwardAgent=no','-o','ForwardX11=no','-o','PermitLocalCommand=no','-o','RemoteCommand=none','-o','ProxyCommand=none','-o','ProxyJump=none','-o','RequestTTY=no','-o','LogLevel=ERROR',host,remote]

def collect_node(node,temps=True):
    kind=node['kind']
    row=dict(id=node['id'],status='未登録' if kind=='unregistered' else 'ホスト鍵確認待ち' if kind=='host-key-unconfirmed' else '取得不可・稼働不明',sampled_at=None,attempted_at=now(),cpu_pct=None,cpu_model=None,memory=None,gpus=[],fans=[],temperatures=[],disks=[],disk_inventory='unknown',volumes=[],network=[],rtt_ms=None,loss_pct=None,llms=[],source=None)
    try:
        if kind=='local-mac':obs=mac()
        elif kind=='local-linux':obs=linux(temps)
        elif kind.startswith('ssh-'):
            if kind=='ssh-windows':
                encoded=base64.b64encode(WINDOWS.encode('utf-16le')).decode()
                remote='powershell.exe -NoProfile -NonInteractive -EncodedCommand '+encoded
            else:
                # Reuse precisely the same fixed Linux/macOS reader on a
                # configured remote host. No remote file writes or installs.
                src=pathlib.Path(__file__).read_text() if '__file__' in globals() and pathlib.Path(__file__).is_file() else COLLECTOR_SOURCE
                remote='python3 -I -c '+shlex.quote(src)+' --local '+kind.removeprefix('ssh-')+(' --temps' if temps else '')
            argv=ssh_args(node['host'],remote)
            out=command(argv,20)
            obs=json.loads(out) if out else None
            if kind=='ssh-windows' and isinstance(obs,dict):
                storage_cmd='powershell.exe -NoProfile -NonInteractive -EncodedCommand '+base64.b64encode(WINDOWS_STORAGE.encode('utf-16le')).decode()
                storage_out=command(argv[:-1]+[storage_cmd],25)
                if storage_out:
                    try:
                        storage=match_windows_storage(json.loads(storage_out))
                        if storage:obs.update(storage)
                    except (ValueError,TypeError,KeyError):pass
            if kind=='ssh-windows' and not isinstance(obs,dict):
                # A storage provider can be slow on multi-drive systems.
                # Basic observation remains useful, and no second SMART poll.
                fast='powershell.exe -NoProfile -NonInteractive -EncodedCommand '+base64.b64encode(WINDOWS_FAST.encode('utf-16le')).decode()
                out=command(argv[:-1]+[fast],12)
                obs=json.loads(out) if out else None
        else:obs=None
        obs=project_observation(obs)
        if isinstance(obs,dict):
            # Strict output projection; never forward command output or host/IP data.
            row.update({k:obs[k] for k in ('cpu_pct','cpu_model','memory','gpus','fans','temperatures','disks','disk_inventory','volumes','network','rtt_ms','loss_pct','source','sample_seconds') if k in obs})
            row['status']='オンライン';row['sampled_at']=now()
            for disk in row['disks']:
                if disk.get('temperature_c') is not None:disk['temperature_sampled_at']=row['sampled_at']
    except (ValueError,OSError,KeyError,NameError,TypeError):pass
    row['llms']=[read_llm(x) for x in node.get('llms',[])]
    return row

def temp_observation(node):
    remote='powershell.exe -NoProfile -NonInteractive -EncodedCommand '+base64.b64encode(WINDOWS_DISK_TEMP.encode('utf-16le')).decode()
    text=command(ssh_args(node['host'],remote),35)
    rows=[]
    if text:
        try:
            data=json.loads(text)
            for x in data if isinstance(data,list) else []:
                if isinstance(x,dict):
                    t=numeric(x.get('temperature_c'))
                    if t is not None and 0<t<=150:rows.append({'name':label(x.get('name')),'model':label(x.get('model')),'bus':label(x.get('bus')),'total_bytes':numeric(x.get('total_bytes')),'temperature_c':t,'temperature_sampled_at':label(x.get('temperature_sampled_at'))})
        except (ValueError,TypeError):pass
    return {'type':'temperature','node_id':node['id'],'sampled_at':now(),'values':rows}

def initial_node(node):
    kind=node['kind']
    status='未登録' if kind=='unregistered' else 'ホスト鍵確認待ち' if kind=='host-key-unconfirmed' else '取得中'
    return dict(id=node['id'],status=status,sampled_at=None,attempted_at=now(),cpu_pct=None,cpu_model=None,memory=None,gpus=[],fans=[],temperatures=[],disks=[],disk_inventory='unknown',volumes=[],network=[],rtt_ms=None,loss_pct=None,llms=[],source=None)

def read_config(path):
    p=pathlib.Path(path)
    if not p.is_file() or p.is_symlink() or p.stat().st_uid!=os.getuid() or stat.S_IMODE(p.stat().st_mode)&0o077:raise SystemExit(3)
    return validate_config(json.loads(p.read_text()))

def emit(obj):
    print(json.dumps(obj,ensure_ascii=True,allow_nan=False,separators=(',',':')),flush=True)

def stream(config,temps):
    nodes=config['nodes']
    emit({'type':'manifest','nodes':[initial_node(n) for n in nodes],'warnings':config.get('warnings',[])})
    # Publish a node immediately after its base read. Disk sensors are separate
    # and never delay the first resource values from other nodes.
    with concurrent.futures.ThreadPoolExecutor(max_workers=3) as base, concurrent.futures.ThreadPoolExecutor(max_workers=2) as sensor:
        pending={base.submit(collect_node,n,temps):('base',n) for n in nodes}
        while pending:
            completed,_=concurrent.futures.wait(list(pending),return_when=concurrent.futures.FIRST_COMPLETED)
            for f in completed:
                stage,n=pending.pop(f)
                if stage=='base':
                    row=f.result();emit({'type':'node','node':row})
                    if temps and n['kind']=='ssh-windows' and row['status']=='オンライン' and row['disks']:
                        pending[sensor.submit(temp_observation,n)]=('temp',n)
                else:emit(f.result())

def main():
    if len(sys.argv) in (3,4) and sys.argv[1]=='--local' and sys.argv[2] in ('mac','linux') and (len(sys.argv)==3 or sys.argv[3]=='--temps'):
        print(json.dumps(mac() if sys.argv[2]=='mac' else linux(len(sys.argv)==4),ensure_ascii=True,allow_nan=False));return
    if len(sys.argv) in (3,4) and sys.argv[1]=='--stream':
        stream(read_config(sys.argv[2]),len(sys.argv)==4 and sys.argv[3]=='--temps');return
    if len(sys.argv)!=2:raise SystemExit(2)
    config=read_config(sys.argv[1])
    with concurrent.futures.ThreadPoolExecutor(max_workers=3) as e:
        rows=list(e.map(collect_node,config['nodes']))
    emit(dict(generated_at=now(),nodes=rows,warnings=config.get('warnings',[])))
if __name__=='__main__':main()
