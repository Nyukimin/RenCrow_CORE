#ifndef RENCROW_OWNER_XPC_GATE
#define RENCROW_OWNER_XPC_GATE
#include <xpc/xpc.h>
#include <stdint.h>
int rencrow_xpc_install_gate(xpc_connection_t accepted, const char *requirement);
int rencrow_xpc_bind_installed_listener(xpc_connection_t listener, const char *requirement, uintptr_t handle);
int rencrow_xpc_bind_fixture_listener(xpc_connection_t listener,const char *requirement,uintptr_t handle);
#endif
