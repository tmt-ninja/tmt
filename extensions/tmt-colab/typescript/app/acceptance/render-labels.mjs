import ts from 'typescript';
import {readdirSync,readFileSync,writeFileSync} from 'node:fs';
const labels=[];
for(const file of readdirSync('src',{recursive:true})){
 if(!/\.tsx?$/.test(file)||file.endsWith('.d.ts')) continue;
 const path='src/'+file;
 let source=readFileSync(path,'utf8');
 if(!/useState|useReducer|useSyncExternalStore/.test(source)) continue;
 const tree=ts.createSourceFile(path,source,ts.ScriptTarget.Latest,true);
 const edits=[];
 function visit(n){
   if(ts.isFunctionDeclaration(n)&&n.name&&!/^(OpenPage|Page|PageFrame|StructuredPage|use[A-Z])/.test(n.name.text)) return;
   if(ts.isFunctionDeclaration(n)&&n.body&&n.name&&/^(OpenPage|Page|PageFrame|StructuredPage)$/.test(n.name.text)&&ts.isSourceFile(n.parent)){
     edits.push([n.end,';(globalThis as any).__why?.label('+n.name.text+',"'+n.name.text+'");']);
   }
   if(!/^(router|structured-page|use-|page-|block-|agent-|annotation|owner-|thread-|terminal-|connection|reference-|reply-|ticket-|work-|linked-|cross-|edit-|quick-|mockup-|task-|remote-|notification|needs-|panel-|media)/.test(file))return;
   if(ts.isVariableStatement(n)&&ts.isBlock(n.parent)){
     for(const d of n.declarationList.declarations){
       if(!ts.isArrayBindingPattern(d.name)||!d.initializer||!ts.isCallExpression(d.initializer)) continue;
       if(!/\buse(State|Reducer)$/.test(d.initializer.expression.getText(tree))) continue;
       const setter=d.name.elements[1]?.name;
       if(!setter||!ts.isIdentifier(setter)) continue;
       const label=file+':'+(1+tree.getLineAndCharacterOfPosition(d.getStart()).line)+' '+setter.text;
       edits.push([n.end,';zzLabel('+setter.text+','+labels.push(label)+');']);
     }
   }
   if(file==='router.tsx'&&ts.isCallExpression(n)&&n.expression.getText(tree)==='useSyncExternalStore'&&n.arguments[1]){
     const a=n.arguments[1];
     const label=file+':'+(1+tree.getLineAndCharacterOfPosition(n.getStart()).line)+' store '+n.arguments[0].getText(tree).slice(0,42);
     edits.push([a.getStart(),'(<T,>(f:T):T=>{(globalThis as any).__why?.label(f,'+JSON.stringify(label)+');return f;})('],[a.end,')']);
   }
   ts.forEachChild(n,visit);
 }
 visit(tree);
 for(const [at,code] of edits.sort((a,b)=>b[0]-a[0])) source=source.slice(0,at)+code+source.slice(at);
 if(source.includes(';zzLabel(')) source+='\nimport {zzLabel} from "'+('../'.repeat(file.split('/').length-1)||'./')+'render-label.js";\n';
 if(edits.length) writeFileSync(path,source);
}
writeFileSync('acceptance/render-labels.json',JSON.stringify(labels));
writeFileSync('src/render-label.ts','export const zzLabel = (globalThis as any).zz ?? (()=>{});\n');
