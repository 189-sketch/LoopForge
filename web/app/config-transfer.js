let dismissConfigToast;
function configToast(message){
  dismissConfigToast?.();
  dismissConfigToast=toast(message,'ok',5000);
}

async function exportConfigFile(projectId,workflowId=''){
  if((workflowId&&state.workflowDirty&&state.workflow?.id===workflowId)||(!workflowId&&projectAdminDirty())){
    return toast(lfT('请先保存或放弃未保存的修改','Save or discard your changes first.'),'warn');
  }
  const query=workflowId?'?workflowId='+encodeURIComponent(workflowId):'';
  try{
    const response=await fetch('/api/projects/'+encodeURIComponent(projectId)+'/config/export'+query);
    if(!response.ok)throw new Error((await response.json()).error||'HTTP '+response.status);
    const url=URL.createObjectURL(await response.blob());
    const link=document.createElement('a');
    link.href=url;
    link.download=(workflowId?'loop-':'project-')+(workflowId||projectId)+'.json';
    link.click();
    setTimeout(()=>URL.revokeObjectURL(url),30000);
    configToast(lfT('导出完成。分享前请检查脚本、提示词和附件中是否含敏感信息。','Exported. Check scripts, prompts and files for secrets before sharing.'));
  }catch(err){toast(err.message,'err')}
}

function pickConfigFile(projectId,single){
  if(!single&&projectAdminDirty())return toast(lfT('请先保存或放弃项目修改','Save or discard your project changes first.'),'warn');
  const picker=document.createElement('input');
  picker.type='file';
  picker.accept='.json,application/json';
  picker.onchange=()=>{if(picker.files[0])importConfigFile(projectId,single,picker.files[0])};
  picker.click();
}

async function importConfigFile(projectId,single,file){
  const project=state.data.projects.find(p=>p.id===projectId);
  if(!project)return;
  if(file.size>128*1024*1024)return toast(lfT('文件超过 128 MiB','File exceeds 128 MiB.'),'err');
  const confirmed=await afConfirm({
    title:single?lfT('导入 LOOP','Import LOOP'):lfT('导入项目配置','Import project configuration'),
    message:lfT(`将「${file.name}」作为副本导入「${project.name}」。LOOP 保存为草稿，定时任务和知识连接器默认停用。仅导入可信文件，使用前请复核脚本、审批人、通知及凭据。`,`Import “${file.name}” into “${project.name}” as copies? LOOPs start as drafts. Schedules and knowledge connectors are disabled. Only import trusted files and review scripts, approvers, notifications and credentials before use.`),
    messageData:true,confirmText:lfT('导入','Import')
  });
  if(!confirmed)return;
  let result;
  try{
    result=await api('/api/projects/'+encodeURIComponent(projectId)+'/config/import'+(single?'?scope=workflow':''),{method:'POST',body:file});
  }catch(err){return toast(err.message,'err',6000)}
  try{
    const data=await api('/api/bootstrap');
    for(const key of ['projects','repositories','workflows','agents','rules','skills','mcpServers','sandboxes','scheduleJobs']){
      if(Array.isArray(data[key]))state.data[key]=data[key];
    }
    if(single&&state.projectFilter===projectId){
      state.sopScope='project';
      renderSOPCatalog();
      if(result.workflowId)openSOPDesigner(result.workflowId);
    }else if(!single&&state.projectAdminDetailId===projectId&&!projectAdminDirty()){
      renderProjectAdmin({force:true});
    }
    const items=['workflows','agents','scheduleJobs','knowledgeConnectors'];
    const names=lfT(['LOOP','角色','定时任务','知识连接器'],['LOOPs','roles','schedules','connectors']);
    const summary=items.map((key,i)=>result[key]?`${result[key]} ${names[i]}`:'').filter(Boolean).join(lfT('、',', '));
    configToast(lfT(`已导入「${project.name}」`,`Imported into “${project.name}”`)+(summary?' · '+summary:''));
  }catch(err){
    console.error('[config] refresh after import',err);
    toast(lfT('导入已完成，请刷新页面查看','Import succeeded. Refresh the page to view the changes.'),'warn');
  }
}
