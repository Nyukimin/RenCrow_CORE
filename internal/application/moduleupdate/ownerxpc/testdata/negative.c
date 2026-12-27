#include <xpc/xpc.h>
#include <dispatch/dispatch.h>
#include <stdio.h>
#include <unistd.h>
#include <stdlib.h>
#include "../gate_darwin.h"
// Fixture does not call the installed listener bridge; these are inert linker stubs.
uintptr_t rencrowOwnerXPCAccept(uintptr_t h){(void)h;return 0;}
char *rencrowOwnerXPCDelivery(uintptr_t h,uint32_t u,uint32_t a,void *p,size_t n){(void)h;(void)u;(void)a;(void)p;(void)n;return NULL;}
void rencrowOwnerXPCClose(uintptr_t h){(void)h;}
int main(void){
 if(getuid()==0||geteuid()==0)return 2;
 dispatch_queue_t q=dispatch_queue_create("toy.owner.xpc.fixture",DISPATCH_QUEUE_SERIAL);
 dispatch_semaphore_t sem=dispatch_semaphore_create(0);
 __block int result=3;
 xpc_connection_t listener=xpc_connection_create(NULL,q);
 if(!listener)return 4;
 xpc_connection_set_event_handler(listener,^(xpc_object_t e){
   if(xpc_get_type(e)!=XPC_TYPE_CONNECTION)return;
   xpc_connection_t incoming=(xpc_connection_t)e;
   xpc_retain(incoming);
   xpc_connection_set_event_handler(incoming,^(xpc_object_t m){
     if(xpc_get_type(m)==XPC_TYPE_DICTIONARY){
       xpc_object_t r=xpc_dictionary_create_reply(m);
       if(r){xpc_dictionary_set_string(r,"fixture","unrelated");xpc_connection_send_message(incoming,r);xpc_release(r);}
     }else if(m==XPC_ERROR_CONNECTION_INVALID){xpc_release(incoming);}
   });
   xpc_connection_activate(incoming);
 });
 xpc_connection_activate(listener);
 xpc_endpoint_t endpoint=xpc_endpoint_create(listener);
 xpc_connection_t client=xpc_connection_create_from_endpoint(endpoint);
 xpc_release(endpoint);
 if(!client)return 5;
 // Negative gate on receiving client: no Apple broad anchor accepted, a
 // deliberately unrelated requirement must reject the real reply.
 int rc=rencrow_xpc_install_gate(client,"identifier \"com.rencrow.fixture.never-owner-c200da8e\"");
 if(rc!=0){puts("native XPC gate unavailable");return 6;}
 xpc_connection_set_event_handler(client,^(xpc_object_t e){
   if(e==XPC_ERROR_CONNECTION_INVALID)return;
   if(e==XPC_ERROR_PEER_CODE_SIGNING_REQUIREMENT){result=0;dispatch_semaphore_signal(sem);}
 });
 xpc_connection_activate(client);
 xpc_object_t req=xpc_dictionary_create(NULL,NULL,0);
 xpc_dictionary_set_string(req,"fixture","request");
 xpc_connection_send_message_with_reply(client,req,q,^(xpc_object_t r){
   if(r==XPC_ERROR_PEER_CODE_SIGNING_REQUIREMENT)result=0;
   else result=7;
   dispatch_semaphore_signal(sem);
 });
 xpc_release(req);
 if(dispatch_semaphore_wait(sem,dispatch_time(DISPATCH_TIME_NOW,5*NSEC_PER_SEC))!=0)result=8;
 xpc_connection_cancel(client);xpc_connection_cancel(listener);
 if(result==0)puts("native XPC wrong code requirement rejected");
 else printf("native XPC test inconclusive (%d)\n",result);
 return result;
}
