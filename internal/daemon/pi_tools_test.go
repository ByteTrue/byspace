package daemon

import (
	"os/exec"
	"strings"
	"testing"
)

func TestPiMissingConfirmationExtension(t *testing.T) {
	c := &codexProcess{protocol: "pi", send: make(chan result, 1), messages: make(chan codexMessage, 1)}
	go func() {
		request := <-c.send
		c.messages <- codexMessage{Method: "response", Params: result{"id": request["id"], "success": true, "data": result{"sessionId": "fixture"}}}
	}()
	if _, err := c.openNative(result{}); err == nil || !strings.Contains(err.Error(), "confirmation extension") {
		t.Fatal(err)
	}
}

func TestPiToolConfirmation(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Pi extension test needs Node")
	}
	cmd := exec.Command(node, "--input-type=module")
	cmd.Stdin = strings.NewReader(`
 import assert from "node:assert/strict"
 const tools=[]
 ` + piToolsModule + `
 const events={}
 let ready=false
 install({on:(name,fn)=>events[name]=fn})
 assert.equal(typeof events.tool_call,"function")
 await events.session_start({}, {ui:{setStatus:(key,value)=>ready=key==="byspace.confirm"&&value==="ready"}})
 assert.ok(ready)
 for(const toolName of ["edit","write","bash"]){
   const event={toolName,input:{path:"qa.txt",content:"test"}}
   for(const answer of [false,undefined,true,"yes"]){
     let asked=false
     const result=await events.tool_call(event,{hasUI:true,ui:{confirm:async(title,message)=>{
       assert.ok(title.includes(toolName))
       assert.deepEqual(JSON.parse(message),event.input)
       asked=true
       return answer
     }}})
     assert.ok(asked)
     assert.equal(result?.block===true,answer!==true)
   }
   assert.ok((await events.tool_call(event,{hasUI:false})).block)
   assert.ok((await events.tool_call(event,{hasUI:true,ui:{confirm:async()=>{throw Error("closed")}}})).block)
 }
 assert.equal(await events.tool_call({toolName:"read"},{}),undefined)
 `)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
}
