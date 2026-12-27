//go:build darwin && cgo

#include "client_darwin.h"
#include "gate_darwin.h"
#include <dispatch/dispatch.h>
#include <mach/mach.h>
#include <mach/task_info.h>
#include <bsm/libbsm.h>
#include <unistd.h>
#include <stdlib.h>
#include <string.h>
#include <stdatomic.h>

xpc_connection_t rencrow_owner_client_connect(const char *req){
 if(geteuid()==0||!req||!*req)return NULL;
 // Fixed named privileged bootstrap namespace; never caller-supplied service.
 xpc_connection_t c=xpc_connection_create_mach_service("com.rencrow.owner-module-update",NULL,XPC_CONNECTION_MACH_SERVICE_PRIVILEGED);
 if(!c)return NULL;
 int rc=rencrow_xpc_install_gate(c,req);
 xpc_connection_set_event_handler(c,^(xpc_object_t e){(void)e;});
 xpc_connection_activate(c);
 if(rc!=0){xpc_connection_cancel(c);xpc_release(c);return NULL;}
 return c;
}
xpc_connection_t rencrow_owner_fixture_client_connect(const char *req){
 if(geteuid()==0||!req||!*req)return NULL;
 // Fixed named privileged bootstrap namespace; never caller-supplied service.
 xpc_connection_t c=xpc_connection_create_mach_service("com.rencrow.owner-module-update.fixture",NULL,XPC_CONNECTION_MACH_SERVICE_PRIVILEGED);
 if(!c)return NULL;
 int rc=rencrow_xpc_install_gate(c,req);
 xpc_connection_set_event_handler(c,^(xpc_object_t e){(void)e;});
 xpc_connection_activate(c);
 if(rc!=0){xpc_connection_cancel(c);xpc_release(c);return NULL;}
 return c;
}
int rencrow_owner_client_self(uint32_t *uid,uint32_t *asid){
 if(!uid||!asid)return -1;
 audit_token_t t={0};mach_msg_type_number_t count=TASK_AUDIT_TOKEN_COUNT;
 if(task_info(mach_task_self(),TASK_AUDIT_TOKEN,(task_info_t)&t,&count)!=KERN_SUCCESS||count!=TASK_AUDIT_TOKEN_COUNT)return -1;
 *uid=(uint32_t)audit_token_to_euid(t);*asid=(uint32_t)audit_token_to_asid(t);
 return (*uid==(uint32_t)geteuid()&&*asid!=0&&*asid!=UINT32_MAX)?0:-1;
}
typedef struct {atomic_int refs;dispatch_semaphore_t sem;char *bytes;size_t n;} response;
static void drop(response *s){if(atomic_fetch_sub(&s->refs,1)==1){free(s->bytes);dispatch_release(s->sem);free(s);}}
char *rencrow_owner_client_exchange(xpc_connection_t c,const void *payload,size_t n,int64_t timeout,size_t *reply_len){
 if(!c||!payload||n==0||n>8192||timeout<=0||!reply_len)return NULL;
 response *s=calloc(1,sizeof(*s));if(!s)return NULL;
 atomic_init(&s->refs,2);s->sem=dispatch_semaphore_create(0);
 if(!s->sem){free(s);return NULL;}
 xpc_object_t req=xpc_dictionary_create(NULL,NULL,0);
 xpc_dictionary_set_data(req,"payload",payload,n);xpc_retain(c);
 xpc_connection_send_message_with_reply(c,req,dispatch_get_global_queue(DISPATCH_QUEUE_PRIORITY_DEFAULT,0),^(xpc_object_t r){
   // Per-message code requirement has already checked this real reply.
   // XPC error, unknown peer or non-root server is not a trusted reply.
   if(xpc_get_type(r)==XPC_TYPE_DICTIONARY&&xpc_connection_get_euid(c)==0&&xpc_dictionary_get_count(r)==1){
     size_t rn=0;const void *p=xpc_dictionary_get_data(r,"payload",&rn);
     if(p&&rn>0&&rn<=8192){s->bytes=malloc(rn);if(s->bytes){memcpy(s->bytes,p,rn);s->n=rn;}}
   }
   dispatch_semaphore_signal(s->sem);xpc_release(c);drop(s);
 });
 xpc_release(req);
 char *out=NULL;
 if(dispatch_semaphore_wait(s->sem,dispatch_time(DISPATCH_TIME_NOW,timeout))==0){out=s->bytes;s->bytes=NULL;*reply_len=s->n;}
 else xpc_connection_cancel(c);
 drop(s);
 return out;
}
void rencrow_owner_client_close(xpc_connection_t c){if(c){xpc_connection_cancel(c);xpc_release(c);}}
