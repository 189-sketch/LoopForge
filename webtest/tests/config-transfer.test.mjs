import test from 'node:test';
import assert from 'node:assert/strict';
import { loadApp, settle } from '../lib/load-app.mjs';

test('edit profile validates password confirmation and refreshes the account badge',async t=>{
  const path='/api/auth/profile';
  const app=await loadApp({hash:'settings',routes:[
    {path,body:{chineseName:'原名',hasPassword:true}},
    {path,method:'PUT',body:{chineseName:'新名字',hasPassword:true}},
  ]});
  t.after(app.close);
  const {document,router}=app;
  document.querySelector('#editOwnProfile').click();
  await settle();
  const form=document.querySelector('#ownProfileDialog form');
  assert.equal(form.elements.chineseName.value,'原名');
  form.elements.chineseName.value='新名字';
  form.querySelector('details').open=true;
  form.elements.currentPassword.value='old-password';
  form.elements.newPassword.value='new-password';
  form.requestSubmit();
  assert.match(form.querySelector('[role=alert]').textContent,/不一致/);
  assert.equal(router.calls.filter(c=>c.path===path&&c.method==='PUT').length,0);
  form.elements.confirmPassword.value='new-password';
  form.requestSubmit();
  await settle();
  assert.deepEqual(router.calls.find(c=>c.path===path&&c.method==='PUT').body,{
    chineseName:'新名字',currentPassword:'old-password',newPassword:'new-password',
  });
  assert.equal(document.querySelector('#ownProfileDialog'),null);
  assert.equal(document.querySelector('#personalSettingsAccount b').textContent,'新名字');
});

test('download and import use the selected project and the correct scope',async t=>{
  const app=await loadApp({hash:'sops'});
  t.after(app.close);
  const {document,window,router,evaluate}=app;
  const downloads=[];
  window.HTMLAnchorElement.prototype.click=function(){downloads.push(this.download)};
  evaluate("state.sopScope='project';state.projectFilter='project-1';renderSOPCatalog()");
  document.querySelector('[data-sop-menu="flow-1"]').click();
  document.querySelector('[data-export-workflow="flow-1"]').click();
  await settle();
  assert.equal(downloads[0],'loop-flow-1.json');
  const base='/api/projects/project-1/config/';
  router.post(base+'import',{workflows:2,agents:1,scheduleJobs:0,knowledgeConnectors:0});
  assert.ok(router.calls.some(c=>c.path===base+'export'&&c.search==='?workflowId=flow-1'));
  evaluate("openProjectAdminDetail('project-1')");
  document.querySelector('[data-export-project]').click();
  await settle();
  assert.equal(downloads[1],'project-project-1.json');
  for(const single of [true,false]){
    const pending=evaluate("importConfigFile('project-1',"+single+",new File(['{}'],'test.json'))");
    await settle();
    document.querySelector('#confirmOkBtn').click();
    await pending;
    const last=router.calls.filter(c=>c.path===base+'import').at(-1);
    assert.equal(last.method,'POST');
    assert.equal(last.search,single?'?scope=workflow':'');
    assert.equal(last.body.name,'test.json');
    const messages=document.querySelectorAll('#toastContainer .toast-ok:not(.leaving)');
    assert.equal(messages.length,1);
    assert.match(messages[0].textContent,/Atlas.*2 LOOP/);
    assert.doesNotMatch(messages[0].textContent,/0 定时任务/);
  }
});
