//go:build darwin && cgo

#include "gate_darwin.h"
#include <errno.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <dispatch/dispatch.h>
#include <stdatomic.h>

extern uintptr_t rencrowOwnerXPCAccept(uintptr_t listener);
extern char *rencrowOwnerXPCDelivery(uintptr_t handle,uint32_t uid,uint32_t asid,void *payload,size_t length);
extern void rencrowOwnerXPCClose(uintptr_t handle);

int rencrow_xpc_install_gate(xpc_connection_t accepted, const char *requirement) {
 if (!accepted || !requirement || !*requirement) return EINVAL;
 if (__builtin_available(macOS 12.0, *)) return xpc_connection_set_peer_code_signing_requirement(accepted,requirement);
 return ENOTSUP;
}

static void reject_peer(xpc_connection_t peer) {
 xpc_connection_set_event_handler(peer,^(xpc_object_t x){(void)x;});
 xpc_connection_activate(peer);
 xpc_connection_cancel(peer);
}

static int bind_exact_listener(xpc_connection_t listener,const char *requirement,uintptr_t handle,const char *expected){
 if (geteuid()!=0 || !listener || !requirement || !*requirement || !handle) return EACCES;
 const char *name=xpc_connection_get_name(listener);
 if (!name || strcmp(name,expected)!=0) return EACCES;
 // Each accepted connection has its own gate; no listener creation, launchd
 // service registration or arbitrary endpoint is done here. The installed
 // root entry must supply a fresh inactive listener for the fixed service.
 char *req=strdup(requirement);
 if(!req)return ENOMEM;
 xpc_connection_set_context(listener, req);
 xpc_connection_set_finalizer_f(listener, free);
 xpc_connection_set_event_handler(listener,^(xpc_object_t event){
   if(xpc_get_type(event)!=XPC_TYPE_CONNECTION)return;
   xpc_connection_t peer=(xpc_connection_t)event;
   if(rencrow_xpc_install_gate(peer,req)!=0){reject_peer(peer);return;}
   uintptr_t h=rencrowOwnerXPCAccept(handle);
   if(!h){reject_peer(peer);return;}
   dispatch_queue_t q=dispatch_queue_create("rencrow.owner.peer",DISPATCH_QUEUE_SERIAL);
   if(!q){rencrowOwnerXPCClose(h);reject_peer(peer);return;}
   xpc_connection_set_target_queue(peer,q);
   dispatch_release(q);
   xpc_retain(peer);
   xpc_connection_set_event_handler(peer,^(xpc_object_t msg){
     // The only callback to Go is a real dictionary delivered AFTER the
     // native per-message gate was successfully configured. No error event
     // can manufacture a positive authorization flag.
     if(msg==XPC_ERROR_CONNECTION_INVALID){rencrowOwnerXPCClose(h);xpc_release(peer);return;}
     if(xpc_get_type(msg)==XPC_TYPE_ERROR){xpc_connection_cancel(peer);return;}
     if(xpc_get_type(msg)!=XPC_TYPE_DICTIONARY)return;
     xpc_object_t reply=xpc_dictionary_create_reply(msg);
     if(!reply)return; // never execute on an unreplyable fire-and-forget request
     size_t n=0;
     const void *payload=xpc_dictionary_get_data(msg,"payload",&n);
     uint32_t uid=(uint32_t)xpc_connection_get_euid(peer);
     uint32_t asid=(uint32_t)xpc_connection_get_asid(peer);
     char *out=NULL;
     if(xpc_dictionary_get_count(msg)==1 && payload && n>0 && n<=8192 && uid!=UINT32_MAX && asid!=UINT32_MAX && asid!=0)
       out=rencrowOwnerXPCDelivery(h,uid,asid,(void*)payload,n);
     const char *r=out?out:"{\"status\":\"denied\"}";
     xpc_dictionary_set_data(reply,"payload",r,strlen(r));
     xpc_connection_send_message(peer,reply);
     free(out);
     xpc_release(reply);
   });
   xpc_connection_activate(peer);
 });
 xpc_connection_activate(listener);
 return 0;
}

int rencrow_xpc_bind_installed_listener(xpc_connection_t listener,const char *requirement,uintptr_t handle){return bind_exact_listener(listener,requirement,handle,"com.rencrow.owner-module-update");}
int rencrow_xpc_bind_fixture_listener(xpc_connection_t listener,const char *requirement,uintptr_t handle){return bind_exact_listener(listener,requirement,handle,"com.rencrow.owner-module-update.fixture");}
