package config

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPiHookStream(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("requires Node and executable scripts")
	}
	dir := t.TempDir()
	write := func(name, src string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(src), 0755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	bin, _ := ResolveHookBinary("pi", "")
	if bin != "dodo" {
		t.Fatalf("default binary %q", bin)
	}
	write("extension.mjs", buildPiHookExtension(bin))
	fake := write("fake dodo", `#!/usr/bin/env node
const fs = require("node:fs");
if (!process.argv.includes("--stream") || !process.argv.includes("--strict")) process.exit(1);
require("node:readline").createInterface({input:process.stdin}).on("line", line=>{
  const event=JSON.parse(line);
  fs.appendFileSync("events",JSON.stringify({pid:process.pid,event})+"\n");
  if (event.tool_name === "slow") return;
  if (event.tool_name==="empty") return console.log("{}");
  if (event.tool_name==="legacy") return console.log(JSON.stringify({ok:true,decision:"allow"}));
  console.log(JSON.stringify(event.tool_name==="blocked" ? {decision:"deny",reason:"policy"} : {ok:true,piPolicyChecked:true,decision:"allow",additionalContext:"hello"}));
});
`)
	run := write("test.mjs", `import register from "./extension.mjs";
import assert from "node:assert/strict";
import fs from "node:fs";
const handlers={};
register({on:(event,fn)=>{handlers[event]=fn}});
const ctx={cwd:process.cwd(),sessionManager:{getBranch(){throw Error("secret")}}};
assert.equal((await handlers.before_agent_start({},ctx)).message.content,"hello");
const responses=await Promise.all(["allowed","allowed","blocked"].map(toolName=>handlers.tool_call({
  toolName,input:{path:"ok.txt",file_path:"https://secret",command:"echo secret",content:"secret",nested:{token:"secret"}}
},ctx)));
assert.deepEqual(responses.slice(0,2),[undefined,undefined]);
assert.ok(responses[2].block && responses[2].reason.includes("policy"));
assert.deepEqual(await handlers.tool_call({toolName:"alternate"},ctx),responses[2]);
await handlers.agent_settled({},ctx);
const rows=fs.readFileSync("events","utf8").trim().split("\n").map(JSON.parse);
assert.equal(rows.length,5);
assert.equal(new Set(rows.map(r=>r.pid)).size,1);
assert.deepEqual(rows[1].event.tool_input,{path:"ok.txt"});
assert.ok(!JSON.stringify(rows).includes("secret"));
await handlers.before_agent_start({},ctx);
for (const toolName of ["empty","legacy"]) {
  assert.equal((await handlers.tool_call({toolName},ctx)).block,true);
  await handlers.before_agent_start({},ctx);
}
process.env.DODO_PI_POLICY_FIELDS="command";
await handlers.tool_call({toolName:"bash",input:{command:"sample"}},ctx);
const event=JSON.parse(fs.readFileSync("events","utf8").trim().split("\n").pop()).event;
assert.deepEqual(event.tool_input,{});
assert.deepEqual(event.pi_policy,{fields:{command:"sample"},incomplete:false});
let tick=false;
setTimeout(()=>{tick=true},10);
const start=Date.now();
const timeout=await handlers.tool_call({toolName:"slow"},ctx);
assert.ok(tick && timeout.block && Date.now()-start<1500);
await handlers.before_agent_start({},ctx);
assert.equal(await handlers.tool_call({toolName:"allowed"},ctx),undefined);
await handlers.session_shutdown({},ctx);
`)
	t.Setenv("DODO_PI_POLICY_FIELDS", "")
	t.Setenv("DODO_CLI", fake)
	t.Setenv("DODO_PANE_UID", "test")
	t.Setenv("DODO_HOOK_DEBUG", "1")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, run)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "getBranch failed") || strings.Contains(string(out), "secret") {
		t.Fatalf("Pi hook: %v %s", err, out)
	}
}
