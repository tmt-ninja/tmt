import { expect, test } from '@playwright/test';
import { startDoor } from './harness/browser.js';
import { run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import type { AcceptanceWorld } from './harness/world.js';

test.afterEach(disposeActiveWorlds);

/** The real CLI's JSON answer. */
const colabJson = (world: AcceptanceWorld, args: string[]) =>
  JSON.parse(run(world, world.binaries.colab, [...args, '--json']));

interface Listed {
  pageId: string;
  title?: string | null;
}

test("serve gives every saved agent one page of its own, under its squad's Work page (#7522)", async () => {
  await withWorld(async (world) => {
    world.linkExtensions();
    const colab = (args: string[]) => colabJson(world, args);
    const work = colab(['create', '--title', 'GUI squad', '--no-open']);
    colab(['set', work.pageId, '--team', 'tmt-gui']);
    const builder = await world.startAgent('builder');
    const loose = await world.startAgent('loose');
    // The real Core's squad room for the team, as Ops makes one: only builder is in it.
    for (const args of [
      ['room', 'create', 'squad-tmt-gui', '--json'],
      ['room', 'join', 'squad-tmt-gui', '--identity', builder.id, '--json'],
    ]) {
      const done = await world.tmt(args);
      expect(done.code, done.stderr).toBe(0);
    }
    // Every world starts with agent pages off; this one turns them on before serve starts.
    expect(colab(['settings', 'agent-pages', 'on']).agentPages).toBe(true);
    await startDoor(world);

    const own = (name: string) =>
      (colab(['ls']).pages as Listed[]).filter((page) => page.title === name);
    await expect
      .poll(() => [own('builder').length, own('loose').length], {
        message: 'one page for each saved agent',
        timeout: 30_000,
        intervals: [100, 250, 500],
      })
      .toEqual([1, 1]);
    const [builderPage] = own('builder');
    const shown = colab(['show', builderPage!.pageId]).page;
    expect(shown.agent).toEqual({ id: builder.id, name: 'builder' });
    expect(shown.owner).toEqual({ id: builder.id, name: 'builder' });
    // Placed under the team its one squad room names; the agent in no room starts at the top.
    expect(colab(['subpage', 'ls', work.pageId]).children).toEqual([builderPage!.pageId]);
    expect(colab(['show', own('loose')[0]!.pageId]).page.agent.id).toBe(loose.id);

    // The serve already made them: a sync now changes nothing.
    expect(colab(['agents', 'sync'])).toEqual({ created: [], renamed: [], skipped: [] });
  });
});

import {spawnSync} from 'node:child_process';
import {writeFileSync} from 'node:fs';
import {pairBrowser} from './harness/browser.js';
import {freePort,pageAddress} from './harness/ask.js';

test('QA826 empty agent disappears from complete roster then returns',async()=>{
 await withWorld(async world=>{
  world.linkExtensions();
  const builder=await world.startAgent('builder');
  await world.startAgent('loose');
  const cli=(...args:string[])=>colabJson(world,args);
  cli('create','--title','Space seed','--structured','--no-open');
  cli('settings','agent-pages','on');
  cli('agents','sync');
  const pages=(...args:string[])=>cli('ls',...args).pages as Listed[];
  const id=pages().find(row=>row.title==='builder')!.pageId;
  const wrapper=world.root+'/absent';
  writeFileSync(wrapper,`#!/usr/bin/python3
import os,sys,subprocess,json
core=os.environ['TMT_ACCEPTANCE_REAL_TMT']
if sys.argv[1:]==['ls','--json']:
 d=json.loads(subprocess.check_output([core,'ls','--json']))
 d['identities']=[i for i in d['identities'] if i['id']!=${JSON.stringify(builder.id)}]
 print(json.dumps(d))
else: os.execv(core,[core]+sys.argv[1:])
`,{mode:0o700});
  const result=spawnSync(world.binaries.colab,['agents','sync','--json'],{env:{...world.env(),TMT_EXECUTABLE:wrapper},encoding:'utf8',timeout:20000});
  expect(result.status,result.stderr).toBe(0);
  expect(JSON.parse(result.stdout).archived).toHaveLength(1);
  expect(pages().some(row=>row.pageId===id)).toBe(false);
  expect(pages('--archived').some(row=>row.pageId===id)).toBe(true);
  expect(pages().some(row=>row.title==='loose')).toBe(true);
  expect(cli('agents','sync').restored).toHaveLength(1);
  expect(pages().filter(row=>row.title==='builder').map(row=>row.pageId)).toEqual([id]);
 });
});

test('QA826 refused attach CLI and stale picker',async()=>{
 await withWorld(async world=>{
  const door=await startDoor(world,await freePort());
  const cli=(...args:string[])=>colabJson(world,args);
  const [a,b,c,d,e]=['Alpha','Bravo','Charlie','Delta','Echo'].map(title=>cli('create','--title',title,'--structured','--no-open'));
  const attach=(x:any,y:any)=>cli('subpage','attach',x.pageId,y.pageId);
  attach(a,b); attach(b,c);
  const {page}=await pairBrowser(world,'attach');
  await page.goto(new URL(pageAddress(c),door.address).href);
  await page.getByRole('button',{name:'More',exact:true}).click();
  await page.getByRole('menuitem',{name:'Add a sub-page'}).click();
  const picker=page.getByRole('dialog',{name:/Add a sub-page/});
  await picker.getByRole('combobox').fill('Bravo');
  const option=picker.getByRole('option',{name:/Bravo/});
  // An existing parent is excluded by the picker. Move the free candidate while the picker is open.
  await expect(option.or(picker.getByText('No page matches.'))).toBeVisible();
  const filtered=await picker.getByText('No page matches.').isVisible();
  if(filtered){
    await picker.getByRole('combobox').fill('Echo');
    await expect(picker.getByRole('option',{name:/Echo/})).toBeVisible();
  } else await expect(option).toBeVisible();
  console.log('Existing parent filtered',filtered);
  cli('subpage','detach',a.pageId,b.pageId);
  attach(d,b);
  if(filtered){
    attach(d,e);
    await picker.getByRole('option',{name:/Echo/}).click();
  } else await option.click();
  await expect(picker.getByRole('alert')).toContainText('Delta');
  await page.screenshot({path:process.env.COLAB_CAPTURE_DIR+'/refusal.png'});
  if(filtered) cli('subpage','detach',d.pageId,e.pageId);
  cli('delete',e.pageId,'--yes');
  for(const [x,y,why] of [[a,b,'second-parent'],[c,c,'cycle'],[c,d,'cycle'],[c,e,'unavailable']]){
   for(const json of [true,false]){
    const r=spawnSync(world.binaries.colab,['subpage','attach',x.pageId,y.pageId,...(json?['--json']:[])],{env:world.env(),encoding:'utf8',timeout:12000});
    expect(r.status).toBeGreaterThan(0);
    if(json) expect(JSON.parse(r.stderr).reason).toBe(why);
    else { console.log(why,r.stderr); expect(r.stderr.trim().length).toBeGreaterThan(25); if(why==='second-parent') expect(r.stderr).toContain('subpage detach '+d.pageId+' '+b.pageId); }
   }
  }
  expect(cli('subpage','ls',d.pageId).children).toEqual([b.pageId]);
  expect(cli('subpage','ls',b.pageId).children).toEqual([c.pageId]);
  expect(cli('ls').pages).toHaveLength(4);
 });
});
