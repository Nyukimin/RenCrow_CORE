#include <Security/Security.h>
#include <stddef.h>
int fixture_check_self(char team[11],char cdhash[41],int adhoc);
int fixture_no_acl(int fd);
SecKeyRef fixture_generate_ephemeral_key(void);
unsigned char *fixture_public_key(SecKeyRef key,size_t *n);
unsigned char *fixture_sign_digest(SecKeyRef key,const unsigned char digest[32],size_t *n);
void fixture_release_key(SecKeyRef key);
#include <stdint.h>
int fixture_root_parent(char *path,size_t n,uint64_t *sec,uint64_t *usec);
int fixture_check_installer_image(const char *path);
