import ts from 'typescript';
import {readdirSync,readFileSync,writeFileSync} from 'node:fs';
for(const file of readdirSync('src',{recursive:true})){
 if(!/\.tsx?$/.test(file)||file.endsWith('.d.ts')) continue;
 const path='src/'+file;
 let source=readFileSync(path,'utf8');
 if(!/useState|useReducer|useSyncExternalStore/.test(source)) continue;
 const tree=ts.createSourceFile(path,source,ts.ScriptTarget.Latest,true);
 const edits=[];
 function visit(n){
   if(ts.isFunctionDeclaration(n)&&n.body&&n.name&&/^[A-Z]/.test(n.name.text)&&ts.isSourceFile(n.parent)){
     edits.push([n.end,';(globalThis as any).__why?.label('+n.name.text+',"'+n.name.text+'");']);
   }
   if(ts.isVariableStatement(n)&&ts.isBlock(n.parent)){
     for(const d of n.declarationList.declarations){
       if(!ts.isArrayBindingPattern(d.name)||!d.initializer||!ts.isCallExpression(d.initializer)) continue;
       if(!/\buse(State|Reducer)$/.test(d.initializer.expression.getText(tree))) continue;
       const setter=d.name.elements[1]?.name;
       if(!setter||!ts.isIdentifier(setter)) continue;
       const label=file+':'+(1+tree.getLineAndCharacterOfPosition(d.getStart()).line)+' '+setter.text;
       edits.push([n.end,';(globalThis as any).__why?.label('+setter.text+','+JSON.stringify(label)+');']);
     }
   }
   if(ts.isCallExpression(n)&&n.expression.getText(tree)==='useSyncExternalStore'&&n.arguments[1]){
     const a=n.arguments[1];
     const label=file+':'+(1+tree.getLineAndCharacterOfPosition(n.getStart()).line)+' store '+n.arguments[0].getText(tree).slice(0,42);
     edits.push([a.getStart(),'(<T,>(f:T):T=>{(globalThis as any).__why?.label(f,'+JSON.stringify(label)+');return f;})('],[a.end,')']);
   }
   ts.forEachChild(n,visit);
 }
 visit(tree);
 for(const [at,code] of edits.sort((a,b)=>b[0]-a[0])) source=source.slice(0,at)+code+source.slice(at);
 if(edits.length) writeFileSync(path,source);
}
