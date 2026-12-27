//go:build darwin && cgo

#include "fixture_key_darwin.h"
#include <CoreFoundation/CoreFoundation.h>
#include <sys/acl.h>
#include <sys/stat.h>
#include <errno.h>
#include <stdlib.h>
#include <string.h>
#include <stdio.h>

int fixture_no_acl(int fd){
 struct stat a,b;if(fstat(fd,&a))return 0;
 errno=0;acl_t acl=acl_get_fd_np(fd,ACL_TYPE_EXTENDED);
 if(!acl){int e=errno;return e==ENOENT&&fstat(fd,&b)==0&&a.st_dev==b.st_dev&&a.st_ino==b.st_ino;}
 if(acl_valid(acl)!=0){acl_free(acl);return 0;}
 acl_entry_t entry;errno=0;int r=acl_get_entry(acl,ACL_FIRST_ENTRY,&entry),e=errno;acl_free(acl);return r==-1&&e==EINVAL;
}
static int equal(CFTypeRef v,CFStringRef expected){return v&&CFGetTypeID(v)==CFStringGetTypeID()&&CFEqual(v,expected);}
int fixture_check_self(char team[11],char hex[41],int adhoc){
 if(!team||!hex)return 0;
 SecCodeRef live=NULL;CFDictionaryRef info=NULL;SecRequirementRef rule=NULL;CFStringRef req=NULL;int ok=0;
 if(SecCodeCopySelf(kSecCSDefaultFlags,&live)!=errSecSuccess||!live)goto end;
 if(SecCodeCopySigningInformation(live,kSecCSSigningInformation,&info)!=errSecSuccess||!info)goto end;
 if(!equal(CFDictionaryGetValue(info,kSecCodeInfoIdentifier),CFSTR("com.rencrow.owner-module-update.fixture.client")))goto end;
 CFTypeRef f=CFDictionaryGetValue(info,kSecCodeInfoFlags);int64_t flags=0;
 if(!f||CFGetTypeID(f)!=CFNumberGetTypeID()||!CFNumberGetValue(f,kCFNumberSInt64Type,&flags)||!(flags&kSecCodeSignatureRuntime))goto end;
 CFTypeRef t=CFDictionaryGetValue(info,kSecCodeInfoTeamIdentifier);
 if(adhoc){
  if(!(flags&kSecCodeSignatureAdhoc)||t)goto end;
  memset(team,0,11);
 }else{
  if((flags&kSecCodeSignatureAdhoc)||!t||CFGetTypeID(t)!=CFStringGetTypeID()||!CFStringGetCString(t,team,11,kCFStringEncodingASCII)||strlen(team)!=10)goto end;
 }
 for(int i=0;!adhoc&&i<10;i++)if(!((team[i]>='A'&&team[i]<='Z')||(team[i]>='0'&&team[i]<='9')))goto end;
 CFTypeRef hash=CFDictionaryGetValue(info,kSecCodeInfoUnique);
 if(!hash||CFGetTypeID(hash)!=CFDataGetTypeID()||CFDataGetLength(hash)!=20)goto end;
 const UInt8 *b=CFDataGetBytePtr(hash);for(int i=0;i<20;i++)snprintf(hex+2*i,3,"%02x",b[i]);
 CFTypeRef ent=CFDictionaryGetValue(info,kSecCodeInfoEntitlementsDict);
 if(ent){
  if(CFGetTypeID(ent)!=CFDictionaryGetTypeID())goto end;
  CFStringRef forbidden[]={CFSTR("com.apple.security.get-task-allow"),CFSTR("get-task-allow"),CFSTR("com.apple.security.cs.disable-library-validation"),CFSTR("com.apple.security.cs.allow-unsigned-executable-memory"),CFSTR("com.apple.security.cs.allow-dyld-environment-variables"),CFSTR("com.apple.security.cs.disable-executable-page-protection"),CFSTR("com.apple.security.cs.allow-jit"),CFSTR("com.apple.security.cs.debugger")};
  for(size_t i=0;i<sizeof(forbidden)/sizeof(forbidden[0]);i++)if(CFDictionaryContainsKey(ent,forbidden[i]))goto end;
 }
 char requirement[512];int n=adhoc?snprintf(requirement,sizeof(requirement),"identifier \"com.rencrow.owner-module-update.fixture.client\" and cdhash H\"%s\"",hex):snprintf(requirement,sizeof(requirement),"anchor apple generic and identifier \"com.rencrow.owner-module-update.fixture.client\" and certificate leaf[subject.OU] = \"%s\" and cdhash H\"%s\"",team,hex);
 if(n<=0||n>=(int)sizeof(requirement))goto end;
 req=CFStringCreateWithCString(NULL,requirement,kCFStringEncodingUTF8);
 if(!req||SecRequirementCreateWithString(req,kSecCSDefaultFlags,&rule)!=errSecSuccess||!rule)goto end;
 if(SecCodeCheckValidity(live,kSecCSDefaultFlags,rule)!=errSecSuccess)goto end;
 ok=1;
end:
 if(req)CFRelease(req);if(rule)CFRelease(rule);if(info)CFRelease(info);if(live)CFRelease(live);
 if(!ok){memset(team,0,11);memset(hex,0,41);}return ok;
}
SecKeyRef fixture_generate_ephemeral_key(void){
 // Future explicit fixture approval only. Nonpermanent Secure Enclave key;
 // no software fallback, no private export, no Keychain persistence query.
 CFErrorRef error=NULL;int bits=256;CFNumberRef bit=CFNumberCreate(NULL,kCFNumberIntType,&bits);
 SecAccessControlRef ac=SecAccessControlCreateWithFlags(NULL,kSecAttrAccessibleWhenUnlockedThisDeviceOnly,kSecAccessControlPrivateKeyUsage,&error);
 if(error){CFRelease(error);error=NULL;}
 if(!bit||!ac){if(bit)CFRelease(bit);if(ac)CFRelease(ac);return NULL;}
 const void *pk[]={kSecAttrIsPermanent,kSecAttrAccessControl};const void *pv[]={kCFBooleanFalse,ac};
 CFDictionaryRef priv=CFDictionaryCreate(NULL,pk,pv,2,&kCFTypeDictionaryKeyCallBacks,&kCFTypeDictionaryValueCallBacks);
 const void *keys[]={kSecAttrKeyType,kSecAttrKeySizeInBits,kSecAttrTokenID,kSecPrivateKeyAttrs,kSecAttrIsPermanent};
 const void *values[]={kSecAttrKeyTypeECSECPrimeRandom,bit,kSecAttrTokenIDSecureEnclave,priv,kCFBooleanFalse};
 CFDictionaryRef attrs=priv?CFDictionaryCreate(NULL,keys,values,5,&kCFTypeDictionaryKeyCallBacks,&kCFTypeDictionaryValueCallBacks):NULL;
 SecKeyRef key=attrs?SecKeyCreateRandomKey(attrs,&error):NULL;
 if(error)CFRelease(error);if(attrs)CFRelease(attrs);if(priv)CFRelease(priv);CFRelease(bit);CFRelease(ac);
 if(!key)return NULL;
 CFDictionaryRef actual=SecKeyCopyAttributes(key);
 // Fail closed if the API cannot explicitly establish hardware/nonpersistent
 // attributes. Actual nonpermanent hardware support remains unverified.
 if(!actual||!equal(CFDictionaryGetValue(actual,kSecAttrTokenID),kSecAttrTokenIDSecureEnclave)||CFDictionaryGetValue(actual,kSecAttrIsPermanent)!=kCFBooleanFalse){if(actual)CFRelease(actual);CFRelease(key);return NULL;}
 CFRelease(actual);return key;
}
static unsigned char *copy_data(CFDataRef data,size_t *n,size_t max){
 if(!data||!n)return NULL;
 CFIndex s=CFDataGetLength(data);if(s<=0||(size_t)s>max)return NULL;
 unsigned char *p=malloc((size_t)s);if(p){memcpy(p,CFDataGetBytePtr(data),(size_t)s);*n=(size_t)s;}return p;
}
unsigned char *fixture_public_key(SecKeyRef key,size_t *n){
 if(!key||!n)return NULL;SecKeyRef pub=SecKeyCopyPublicKey(key);if(!pub)return NULL;
 CFErrorRef e=NULL;CFDataRef d=SecKeyCopyExternalRepresentation(pub,&e); // PUBLIC key only
 unsigned char *p=copy_data(d,n,65);if(d)CFRelease(d);if(e)CFRelease(e);CFRelease(pub);return p;
}
unsigned char *fixture_sign_digest(SecKeyRef key,const unsigned char digest[32],size_t *n){
 if(!key||!digest||!n||!SecKeyIsAlgorithmSupported(key,kSecKeyOperationTypeSign,kSecKeyAlgorithmECDSASignatureDigestX962SHA256))return NULL;
 CFDataRef input=CFDataCreate(NULL,digest,32);if(!input)return NULL;
 CFErrorRef e=NULL;CFDataRef d=SecKeyCreateSignature(key,kSecKeyAlgorithmECDSASignatureDigestX962SHA256,input,&e);
 unsigned char *p=copy_data(d,n,128);if(d)CFRelease(d);if(e)CFRelease(e);CFRelease(input);return p;
}
void fixture_release_key(SecKeyRef key){if(key)CFRelease(key);}

#include <libproc.h>
#include <sys/proc_info.h>
#include <unistd.h>

int fixture_root_parent(char *path,size_t n,uint64_t *sec,uint64_t *usec){
 if(!path||n<PROC_PIDPATHINFO_MAXSIZE||!sec||!usec)return 0;
 pid_t p=getppid();if(p<=1)return 0;
 struct proc_bsdinfo a={0},b={0};
 if(proc_pidinfo(p,PROC_PIDTBSDINFO,0,&a,sizeof(a))!=sizeof(a)||a.pbi_pid!=(uint32_t)p||a.pbi_uid!=0||a.pbi_ruid!=0)return 0;
 if(proc_pidpath(p,path,(uint32_t)n)<=0)return 0;
 if(proc_pidinfo(p,PROC_PIDTBSDINFO,0,&b,sizeof(b))!=sizeof(b)||getppid()!=p||b.pbi_pid!=a.pbi_pid||b.pbi_uid!=0||b.pbi_ruid!=0||a.pbi_start_tvsec!=b.pbi_start_tvsec||a.pbi_start_tvusec!=b.pbi_start_tvusec)return 0;
 *sec=a.pbi_start_tvsec;*usec=a.pbi_start_tvusec;return (int)p;
}
int fixture_check_installer_image(const char *path){
 if(!path||!*path)return 0;
 SecStaticCodeRef code=NULL;SecRequirementRef rule=NULL;CFDictionaryRef info=NULL;int ok=0;
 CFURLRef url=CFURLCreateFromFileSystemRepresentation(NULL,(const UInt8*)path,strlen(path),false);
 if(!url)goto end;
 if(SecStaticCodeCreateWithPath(url,kSecCSDefaultFlags,&code)!=errSecSuccess||!code)goto end;
 if(SecRequirementCreateWithString(CFSTR("identifier \"com.rencrow.owner-module-update.fixture.installer\""),kSecCSDefaultFlags,&rule)!=errSecSuccess||!rule)goto end;
 if(SecStaticCodeCheckValidity(code,kSecCSStrictValidate|kSecCSCheckAllArchitectures,rule)!=errSecSuccess)goto end;
 if(SecCodeCopySigningInformation((SecCodeRef)code,kSecCSSigningInformation,&info)!=errSecSuccess||!info)goto end;
 if(!equal(CFDictionaryGetValue(info,kSecCodeInfoIdentifier),CFSTR("com.rencrow.owner-module-update.fixture.installer")))goto end;
 CFTypeRef f=CFDictionaryGetValue(info,kSecCodeInfoFlags);int64_t flags=0;
 if(!f||CFGetTypeID(f)!=CFNumberGetTypeID()||!CFNumberGetValue(f,kCFNumberSInt64Type,&flags)||!(flags&kSecCodeSignatureRuntime)||!(flags&kSecCodeSignatureAdhoc)||CFDictionaryGetValue(info,kSecCodeInfoTeamIdentifier))goto end;
 CFTypeRef ent=CFDictionaryGetValue(info,kSecCodeInfoEntitlementsDict);
 if(ent){
  if(CFGetTypeID(ent)!=CFDictionaryGetTypeID())goto end;
  CFStringRef forbidden[]={CFSTR("com.apple.security.get-task-allow"),CFSTR("get-task-allow"),CFSTR("com.apple.security.cs.disable-library-validation"),CFSTR("com.apple.security.cs.allow-unsigned-executable-memory"),CFSTR("com.apple.security.cs.allow-dyld-environment-variables"),CFSTR("com.apple.security.cs.disable-executable-page-protection"),CFSTR("com.apple.security.cs.allow-jit"),CFSTR("com.apple.security.cs.debugger")};
  for(size_t i=0;i<sizeof(forbidden)/sizeof(forbidden[0]);i++)if(CFDictionaryContainsKey(ent,forbidden[i]))goto end;
 }
 ok=1;
end:
 if(info)CFRelease(info);if(rule)CFRelease(rule);if(code)CFRelease(code);if(url)CFRelease(url);return ok;
}
