import ts from 'typescript';
import {readdirSync,readFileSync,writeFileSync} from 'node:fs';
const labels=[];
for(const file of readdirSync('src')){
 if(!/\.tsx?$/.test(file)||file.endsWith('.d.ts')) continue;
 const path='src/'+file;
 let source=readFileSync(path,'utf8');
 if(!/useState|useReducer|useSyncExternalStore/.test(source)) continue;
 const tree=ts.createSourceFile(path,source,ts.ScriptTarget.Latest,true);
 const edits=[];
 for (const fn of tree.statements){
   if(!ts.isFunctionDeclaration(fn)||!fn.body||!fn.name)continue;
   const owner=fn.name.text;
   if(!/^(OpenPage|StructuredPage|use(BlockEditing|Annotations|PageWorkflow|PageRenderer|ReplyNotifications|PagePanels|PageEditor|PageSize|AgentPresentation|AgentDirectory|OwnerActivity|PageHierarchy|LinkedPages|CrossPageTopics|PanelPush|Connection|BlockImages?|BlockImageSession|PageAttachmentDownload|EditLockLayer|ThreadFilter|WorkChat|PageLinks|NeedsYouVersions|TicketLinks))$/.test(owner))continue;
   const group=[], names=[];
   let at;
   for(const n of fn.body.statements){
     if(!ts.isVariableStatement(n))continue;
     for(const d of n.declarationList.declarations){
       if(!ts.isArrayBindingPattern(d.name)||!d.initializer||!ts.isCallExpression(d.initializer))continue;
       if(!/\buse(State|Reducer)$/.test(d.initializer.expression.getText(tree)))continue;
       const setter=d.name.elements[1]?.name;
       if(!setter||!ts.isIdentifier(setter))continue;
       group.push(setter.text);
       names.push(file+':'+(1+tree.getLineAndCharacterOfPosition(d.getStart()).line)+' '+setter.text);
       at=n.end;
     }
   }
   if(group.length)edits.push([at,';(globalThis as any).zz?.('+labels.push(names)+','+group.join(',')+');']);
   function visit(n){
     if(ts.isCallExpression(n)&&n.expression.getText(tree)==='useSyncExternalStore'&&n.arguments[1]){
       const a=n.arguments[1];
       const label=file+':'+(1+tree.getLineAndCharacterOfPosition(n.getStart()).line)+' store '+n.arguments[0].getText(tree).slice(0,42);
       edits.push([a.getStart(),'(<T,>(f:T):T=>{(globalThis as any).zz?.('+labels.push([label])+',f);return f;})('],[a.end,')']);
     }
     ts.forEachChild(n,visit);
   }
   visit(fn.body);
 }
 for(const [at,code] of edits.sort((a,b)=>b[0]-a[0]))source=source.slice(0,at)+code+source.slice(at);
 if(edits.length)writeFileSync(path,source);
}
writeFileSync('acceptance/render-labels.json',JSON.stringify(labels));
