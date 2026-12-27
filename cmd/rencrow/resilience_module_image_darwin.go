//go:build darwin && cgo

package main

/*
#cgo CFLAGS: -Wall -Wextra
#include <libproc.h>
#include <sys/proc_info.h>
#include <mach/vm_prot.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

// Read public libproc process metadata and the executable mapping's vnode.
// No task-for-pid, private XPC API, tracing, memory reading or privilege
// escalation. Missing/ambiguous/kernel-denied evidence fails closed.
typedef struct { uint64_t sec,usec,ino; uint32_t dev,uid; char path[PROC_PIDPATHINFO_MAXSIZE]; } module_image_witness;
static int module_bsd_identity(int pid,struct proc_bsdinfo *b){
    memset(b,0,sizeof(*b));
    return proc_pidinfo(pid,PROC_PIDTBSDINFO,0,b,sizeof(*b))==sizeof(*b)&&b->pbi_pid==(uint32_t)pid&&b->pbi_start_tvsec>0;
}
static int module_loaded_image(int pid, const char *expected, uint64_t ino, uint32_t dev, module_image_witness *out){
    struct proc_bsdinfo first,last;
    memset(out,0,sizeof(*out));
    if(pid<=0||!module_bsd_identity(pid,&first))return 0;
    char path[PROC_PIDPATHINFO_MAXSIZE]={0};
    if(proc_pidpath(pid,path,sizeof(path))<=0||strcmp(path,expected)!=0)return 0;
    uint64_t addr=0;
    int found=0;
    // The exact running executable's file-backed executable mapping must be
    // present and match the protected open descriptor inode/device.
    for(unsigned i=0;i<4096;i++){
        struct proc_regionwithpathinfo r;memset(&r,0,sizeof(r));
        if(proc_pidinfo(pid,PROC_PIDREGIONPATHINFO,addr,&r,sizeof(r))!=sizeof(r))break;
        uint64_t start=r.prp_prinfo.pri_address,size=r.prp_prinfo.pri_size;
        if(size==0||start>UINT64_MAX-size||start+size<=addr)break;
        if((r.prp_prinfo.pri_protection&VM_PROT_EXECUTE)&&r.prp_vip.vip_path[0]&&
           strcmp(r.prp_vip.vip_path,expected)==0&&r.prp_vip.vip_vi.vi_stat.vst_ino==ino&&r.prp_vip.vip_vi.vi_stat.vst_dev==dev){found=1;break;}
        addr=start+size;
    }
    if(!found||!module_bsd_identity(pid,&last)||first.pbi_start_tvsec!=last.pbi_start_tvsec||first.pbi_start_tvusec!=last.pbi_start_tvusec||first.pbi_uid!=last.pbi_uid)return 0;
    char after[PROC_PIDPATHINFO_MAXSIZE]={0};if(proc_pidpath(pid,after,sizeof(after))<=0||strcmp(after,expected)!=0)return 0;
    out->sec=first.pbi_start_tvsec;out->usec=first.pbi_start_tvusec;out->ino=ino;out->dev=dev;out->uid=first.pbi_uid;
    return 1;
}
*/
import "C"

import (
	"context"
	"fmt"
	"path/filepath"
	"unsafe"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
)

// Evidence derived from the actual loaded file-backed executable mapping and
// kernel birth identity. The caller supplies expected inode/device ONLY from
// a freshly opened, trusted root-protected manifest-selected descriptor.
type resilienceDarwinModuleImage struct {
	Epoch  string
	UID    uint32
	Inode  uint64
	Device uint32
}

func readDarwinModuleLoadedImage(ctx context.Context, pid int, path string, inode uint64, device uint32) (resilienceDarwinModuleImage, error) {
	if ctx.Err() != nil || pid <= 0 || !filepath.IsAbs(path) || filepath.Clean(path) != path || inode == 0 {
		return resilienceDarwinModuleImage{}, moduleupdate.ErrDeploymentUnproven
	}
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	var v C.module_image_witness
	if C.module_loaded_image(C.int(pid), cpath, C.uint64_t(inode), C.uint32_t(device), &v) != 1 || ctx.Err() != nil {
		return resilienceDarwinModuleImage{}, moduleupdate.ErrDeploymentUnproven
	}
	return resilienceDarwinModuleImage{Epoch: fmt.Sprintf("pid-%d-%d-%d", pid, uint64(v.sec), uint64(v.usec)), UID: uint32(v.uid), Inode: uint64(v.ino), Device: uint32(v.dev)}, nil
}
