// Synthetic, model-free implementation of the public C boundary for tests.
#include "abi.h"
#include <stdlib.h>
#include <string.h>
#include <stdio.h>
#include <unistd.h>
#include <sys/prctl.h>
extern int ort_fixture(void);
const char *SherpaOnnxGetVersionStr(void) { return "1.12.28"; }
const char *SherpaOnnxGetGitSha1(void) { return "86d3d00e"; }
static float samples[] = {-1.f,0.f,0.5f,1.f};
static SherpaOnnxGeneratedAudio audio = {samples,4,22050};
static int state;
const SherpaOnnxOfflineTts *SherpaOnnxCreateOfflineTts(const SherpaOnnxOfflineTtsConfig *c) {
 if(prctl(PR_GET_NO_NEW_PRIVS,0,0,0,0)!=1 || prctl(PR_GET_DUMPABLE)!=0)return NULL;
 if(!ort_fixture() || c->model.debug || !c->model.kokoro.model ||
 !strstr(c->model.kokoro.model,"kokoro-en-v0_19/model.onnx") ||
 !c->model.kokoro.tokens || !c->model.kokoro.voices || !c->model.kokoro.data_dir) return NULL;
 return (const SherpaOnnxOfflineTts *)&state;
}
const SherpaOnnxGeneratedAudio *SherpaOnnxOfflineTtsGenerate(const SherpaOnnxOfflineTts *tts,const char *text,int32_t sid,float speed) {
 if(strcmp(text,"Synthetic reply")||sid!=3||speed!=1.25f) return NULL;
 // Check only this synthetic process. No argument or environment is logged.
 FILE *f=fopen("/proc/self/cmdline","rb");
 if(!f)return NULL;
 char args[256]={0};
 size_t n=fread(args,1,sizeof(args),f);
 fclose(f);
 if(n>=sizeof(args)||strcmp(args+strlen(args)+1,"__tts")||n!=strlen(args)+7||getenv("PATH"))return NULL;
 if(access("hold-synthetic",F_OK)==0) {
    FILE *pid=fopen("synthetic-worker.pid","wx");
    if(!pid)return NULL;
    fprintf(pid,"%d",getpid());
    fclose(pid);
    sleep(30);
    return NULL;
 }
 state=1;
 return &audio;
}
void SherpaOnnxDestroyOfflineTtsGeneratedAudio(const SherpaOnnxGeneratedAudio *a){ if(a!=&audio||state!=1)_exit(3);state=2; }
void SherpaOnnxDestroyOfflineTts(const SherpaOnnxOfflineTts *t){ if(state!=2)_exit(4); }
