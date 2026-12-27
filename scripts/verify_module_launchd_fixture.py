#!/usr/bin/env python3
"""Opt-in, non-root Darwin launchd/atomic-image lifecycle fixture.

Only a random temporary user-domain job is created; no ports, existing jobs,
models, protected policy, privileged listener or installation are touched.
The actual executable mapping is checked with the same public libproc helper
as the planned module update candidate. Run only with explicit --run-benign-fixture.
"""
import hashlib
import json
import os
import pathlib
import plistlib
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import uuid


def cmd(*args, timeout=10, check=True):
    p = subprocess.run(args, capture_output=True, text=True, timeout=timeout)
    if check and p.returncode:
        raise RuntimeError(f"{pathlib.Path(args[0]).name} failed ({p.returncode})")
    return p


def sha(path):
    h = hashlib.sha256()
    with open(path, 'rb') as f:
        for block in iter(lambda: f.read(65536), b''):
            h.update(block)
    return h.hexdigest()


def main():
    if sys.argv[1:] != ['--run-benign-fixture'] or sys.platform != 'darwin' or os.geteuid() == 0:
        raise SystemExit('requires explicit opt-in on unprivileged Darwin')
    uid = os.geteuid()
    domain = f'user/{uid}'
    label = 'com.rencrow.module-update.fixture.' + uuid.uuid4().hex
    target = f'{domain}/{label}'
    cmd('/bin/launchctl', 'print', domain)
    if cmd('/bin/launchctl', 'print', target, check=False).returncode == 0:
        raise RuntimeError('unexpected fixture label collision')
    work = pathlib.Path(tempfile.mkdtemp(prefix='rencrow-single-update-fixture-')).resolve()
    os.chmod(work, 0o700)
    pids = []
    registered = False
    result = {'nonroot': True, 'unique_job': True, 'no_ports': True, 'old': False, 'replacement_without_overwrite': False,
              'keepalive_new': False, 'rollback_old': False, 'fixture_processes_gone': False, 'bootout_and_cleanup': False}
    def current_pid():
        p = cmd('/bin/launchctl', 'print', target, check=False, timeout=3)
        if p.returncode:
            return None
        m = re.search(r'^\s*pid = (\d+)\s*$', p.stdout, re.M)
        return int(m.group(1)) if m else None
    def wait_pid(previous=None):
        deadline = time.monotonic() + 12
        while time.monotonic() < deadline:
            pid = current_pid()
            if pid and pid != previous:
                return pid
            time.sleep(0.15)
        raise RuntimeError('fixture PID not established in time')
    def bind_image(pid, live, expected):
        st = live.stat()
        if sha(live) != expected or cmd(str(work/'witness'), str(pid), str(live), str(st.st_ino), str(st.st_dev & 0xffffffff),
                                        check=False, timeout=3).returncode:
            raise RuntimeError('actual loaded image witness unproven')
    def atomic_install(source, live, expected):
        staged = work/'stage'
        with open(source, 'rb') as src, open(staged, 'xb') as dst:
            shutil.copyfileobj(src, dst)
            dst.flush()
            os.fchmod(dst.fileno(), 0o755)
            os.fsync(dst.fileno())
        if sha(staged) != expected:
            raise RuntimeError('staged digest differs')
        os.replace(staged, live)
        fd = os.open(work, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(fd)
        finally:
            os.close(fd)
    def stop():
        nonlocal registered
        # ONLY the unique temporary label. Never stop any process by a
        # command-line substring or affect a production launchd job.
        if registered or cmd('/bin/launchctl','print',target,check=False).returncode == 0:
            p = cmd('/bin/launchctl','bootout',target,check=False,timeout=15)
            deadline = time.monotonic()+10
            while time.monotonic()<deadline:
                if cmd('/bin/launchctl','print',target,check=False,timeout=3).returncode != 0:
                    registered=False
                    return
                time.sleep(0.2)
            raise RuntimeError(f'fixture bootout not confirmed ({p.returncode})')
    def start(plist):
        nonlocal registered
        cmd('/bin/launchctl','bootstrap',domain,str(plist),timeout=15)
        registered=True
    try:
        # Two genuinely different benign Mach-O images. They only sleep.
        src = work/'fixture.c'
        src.write_text('''#include <signal.h>\n#include <unistd.h>\n#include <string.h>\n#include <stdio.h>\nstatic volatile sig_atomic_t run=1;\nstatic void stop(int sig){(void)sig;run=0;}\nint main(int argc,char **argv){if(argc>1 && !strcmp(argv[1],"--version")){puts(VERSION);return 0;} signal(SIGTERM,stop);while(run)sleep(1);return 0;}\n''')
        old, new, live, plist = work/'fixture-old', work/'fixture-new', work/'live', work/'fixture.plist'
        for path, version in [(old,'fixture-old-v1'), (new,'fixture-new-v2')]:
            cmd('/usr/bin/clang','-Wall','-Wextra','-Werror','-DVERSION="'+version+'"',str(src),'-o',str(path),timeout=30)
            cmd('/usr/bin/codesign','--verify','--strict',str(path))
            if cmd(str(path),'--version').stdout.strip() != version:
                raise RuntimeError('fixture source version not present')
        old_digest, new_digest = sha(old), sha(new)
        if old_digest == new_digest:
            raise RuntimeError('fixture versions identical')
        # Compile the same native read-only mapping verifier from source.
        native = pathlib.Path(__file__).resolve().parents[1]/'cmd/rencrow/resilience_module_image_darwin.go'
        c = native.read_text().split('/*',1)[1].split('*/',1)[0]
        c = '\n'.join(line for line in c.splitlines() if not line.startswith('#cgo'))
        witness = work/'witness.c'
        witness.write_text(c+'''\nint main(int argc,char **argv){if(argc!=5)return 2;module_image_witness w;return module_loaded_image(atoi(argv[1]),argv[2],strtoull(argv[3],0,10),(uint32_t)strtoul(argv[4],0,10),&w)?0:1;}\n''')
        cmd('/usr/bin/clang','-Wall','-Wextra',str(witness),'-o',str(work/'witness'),timeout=30)
        atomic_install(old,live,old_digest)
        with open(plist,'wb') as f:
            plistlib.dump({'Label':label,'ProgramArguments':[str(live)],'RunAtLoad':True,'KeepAlive':True,'LimitLoadToSessionType':'Background'},f)
        os.chmod(plist,0o600)
        start(plist)
        pid1=wait_pid();pids.append(pid1);bind_image(pid1,live,old_digest);result['old']=True
        inode1=live.stat().st_ino
        atomic_install(new,live,new_digest)
        if current_pid()!=pid1 or live.stat().st_ino==inode1:
            raise RuntimeError('atomic replacement did not retain old process and change inode')
        result['replacement_without_overwrite']=True
        # Exact scoped fixture PID is re-read immediately before TERM.
        if current_pid()!=pid1:raise RuntimeError('fixture PID changed')
        os.kill(pid1,signal.SIGTERM)
        pid2=wait_pid(pid1);pids.append(pid2);bind_image(pid2,live,new_digest);result['keepalive_new']=True
        stop();atomic_install(old,live,old_digest);start(plist)
        pid3=wait_pid(pid2);pids.append(pid3);bind_image(pid3,live,old_digest);result['rollback_old']=True
        stop()
    finally:
        # If cleanup is unconfirmed the fixture's scratch is retained (no
        # dangling executable deletion while a process might be running).
        stop()
        if cmd('/bin/launchctl','print',target,check=False).returncode != 0:
            deadline=time.monotonic()+5
            while time.monotonic()<deadline:
                paths=cmd('/bin/ps','-axo','pid=,comm=').stdout.splitlines()
                retained=[line for line in paths if str(work)+'/live' in line]
                if not retained:
                    result['fixture_processes_gone']=True;break
                time.sleep(0.15)
            if result['fixture_processes_gone']:
                shutil.rmtree(work)
                result['bootout_and_cleanup']=not work.exists()
        print(json.dumps(result,sort_keys=True))
    if not all(result.values()):raise RuntimeError('fixture incomplete')

if __name__ == '__main__':
    main()
