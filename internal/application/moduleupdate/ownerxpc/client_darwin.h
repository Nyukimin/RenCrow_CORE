#include <xpc/xpc.h>
#include <stdint.h>
#include <stddef.h>
xpc_connection_t rencrow_owner_client_connect(const char *requirement);
int rencrow_owner_client_self(uint32_t *uid,uint32_t *asid);
char *rencrow_owner_client_exchange(xpc_connection_t c, const void *payload,size_t n,int64_t timeout_ns,size_t *reply_len);
void rencrow_owner_client_close(xpc_connection_t c);

xpc_connection_t rencrow_owner_fixture_client_connect(const char *requirement);
