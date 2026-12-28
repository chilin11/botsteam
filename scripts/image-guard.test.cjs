// Image guard in resources/extensions/control.ts: a truncated/mislabeled image
// must never reach a provider request (Anthropic 400 "Could not process image").
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict'),{test}=require('node:test'),{stripTypeScriptTypes}=require('node:module');
const source=fs.readFileSync(path.join(__dirname,'..','resources/extensions/control.ts'),'utf8');
const extract=name=>{const m=source.match(new RegExp(`^(?:async )?function ${name}\\([^]*?^\\}`,'m'));assert.ok(m,name);return m[0];};
const {imageProblem,attachImageGuard,sshImageRead}=new Function(stripTypeScriptTypes(['imageProblem','attachImageGuard','sshImageRead'].map(extract).join('\n'))+'; return {imageProblem,attachImageGuard,sshImageRead};')();
const png=fs.readFileSync(path.join(__dirname,'..','resources/packaging/AppIcon-source.png')).toString('base64');
const truncated=png.slice(0,131072); // Exactly what a 128 KiB Shell cap produced.
const hooks=()=>{const on=new Map();attachImageGuard({on:(name,fn)=>on.set(name,fn)});return on;};

test('structural check accepts complete images and rejects truncated or non-image data',()=>{
  assert.deepEqual(imageProblem({data:png}),{mime:'image/png',data:png});
  assert.equal(imageProblem({data:'data:image/png;base64,'+png}).data,png);
  assert.match(imageProblem({data:truncated}).reason,/truncated or incomplete image\/png/);
  assert.match(imageProblem({data:png.slice(0,1001)}).reason,/base64/);
  assert.match(imageProblem({data:Buffer.from('<svg/> not an image').toString('base64')}).reason,/unsupported image format/);
  assert.match(imageProblem({data:''}).reason,/empty/);
  const jpeg=Buffer.concat([Buffer.from([0xff,0xd8,0xff,0xe0]),Buffer.alloc(40,1),Buffer.from([0xff,0xd9])]).toString('base64');
  assert.equal(imageProblem({data:jpeg}).mime,'image/jpeg');
  assert.match(imageProblem({data:Buffer.from([0xff,0xd8,0xff,0xe0,1,2,3,4,5]).toString('base64')}).reason,/truncated/);
});

test('tool_result replaces unusable images, fixes labels and leaves valid results untouched',()=>{
  const on=hooks(),tool=on.get('tool_result');
  assert.equal(tool({content:[{type:'text',text:'ok'},{type:'image',data:png,mimeType:'image/png'}]}),undefined);
  const bad=tool({content:[{type:'text',text:'Output:'},{type:'image',data:truncated,mimeType:'image/png'}],structuredContent:{done:true}});
  assert.equal(bad.content.length,2);assert.equal(bad.content[1].type,'text');
  assert.match(bad.content[1].text,/Image omitted by BotsTeam: truncated/);assert.doesNotMatch(bad.content[1].text,/iVBOR/);
  assert.deepEqual(bad.structuredContent,{done:true});
  const relabeled=tool({content:[{type:'image',data:'data:image/jpeg;base64,'+png,mimeType:'image/jpeg'}]});
  assert.deepEqual(relabeled.content[0],{type:'image',data:png,mimeType:'image/png'});
});

test('context heals history that already holds a bad image and is a no-op otherwise',()=>{
  const context=hooks().get('context_with_system');
  const good=[{role:'user',content:'hi'},{role:'toolResult',content:[{type:'image',data:png,mimeType:'image/png'}]}];
  assert.equal(context({messages:good}),undefined);
  const healed=context({messages:[...good,{role:'toolResult',content:[{type:'text',text:'Script completed'},{type:'image',data:truncated,mimeType:'image/png'}]}]});
  assert.equal(healed.messages[1].content[0].data,png);
  assert.equal(healed.messages[2].content[1].type,'text');
  assert.equal(healed.messages[2].content.some(b=>b.type==='image'),false);
});

test('SSH read returns a resized image only for image-capable models',async()=>{
  const vision={input:['text','image']},resized={data:png,mimeType:'image/png',width:1254,height:1254,originalWidth:1254,originalHeight:1254,wasResized:false};
  const ok=await sshImageRead({path:'shots/a.png',image_base64:png},vision,async(bytes,mime)=>{assert.equal(mime,'image/png');assert.equal(bytes.length,Buffer.from(png,'base64').length);return resized;});
  assert.equal(ok.isError,undefined);assert.equal(ok.content[1].type,'image');assert.match(ok.content[0].text,/Read image file shots\/a.png \[image\/png, 1254x1254\]/);
  const textOnly=await sshImageRead({path:'a.png',image_base64:png},{input:['text']},async()=>resized);
  assert.equal(textOnly.isError,true);assert.equal(textOnly.content.length,1);assert.match(textOnly.content[0].text,/no image input/);
  const cut=await sshImageRead({path:'a.png',image_base64:truncated},vision,async()=>{throw new Error('must not decode');});
  assert.equal(cut.isError,true);assert.match(cut.content[0].text,/truncated/);
  const undecodable=await sshImageRead({path:'a.png',image_base64:png},vision,async()=>null);
  assert.equal(undecodable.isError,true);assert.equal(undecodable.content.some(b=>b.type==='image'),false);
});

test('guard is registered for every Run and the SSH read path uses Pi resizing',()=>{
  assert.match(source,/  attachFastMode\(pi\);\n  attachImageGuard\(pi\);/);
  assert.match(source,/typeof data\.image_base64 === "string"\) \{\n\s*const \{ resizeImage \} = await import\("@earendil-works\/pi-coding-agent"\);\n\s*return await sshImageRead\(data, ctx\?\.model, resizeImage\);/);
});
