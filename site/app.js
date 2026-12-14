const API = (window.SOURCEBOUND_API || (location.protocol === 'file:' ? 'http://127.0.0.1:8098' : location.origin)).replace(/\/$/, '');
const app = document.querySelector('#app');
const params = new URLSearchParams(location.search);
function el(tag,text,parent=app){const node=document.createElement(tag);if(text!==undefined)node.textContent=text;parent.append(node);return node}
function link(text,href,parent=app){const node=el('a',text,parent);node.href=href;return node}
function shortSHA(sha){return sha.toLowerCase().slice(0,12)}
function commitBadge(sha,parent,iconOnly=false){
 const hash=(sha||'').toLowerCase();if(!/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(hash))return;
 const badge=el('span',undefined,parent);badge.className='commit-badge';badge.title=hash;
 const ns='http://www.w3.org/2000/svg',svg=document.createElementNS(ns,'svg');svg.setAttribute('viewBox','0 0 7 7');svg.setAttribute('class','commit-identicon');svg.setAttribute('aria-hidden','true');svg.setAttribute('focusable','false');badge.append(svg);
 const hue=parseInt(hash.slice(-6),16)%360;
 for(let y=0;y<5;y++)for(let x=0;x<3;x++)if(parseInt(hash[y*3+x],16)%2===0){for(const column of x===2?[x]:[x,4-x]){const pixel=document.createElementNS(ns,'rect');pixel.setAttribute('x',column+1);pixel.setAttribute('y',y+1);pixel.setAttribute('width','1');pixel.setAttribute('height','1');pixel.setAttribute('fill',`hsl(${hue} 55% 35%)`);svg.append(pixel)}}
 if(iconOnly)badge.setAttribute('aria-label',hash);else el('code',shortSHA(hash),badge);
}
async function json(path,options){const response=await fetch(API+path,options);const data=await response.json().catch(()=>null);if(!response.ok||!data)throw new Error(data?.message||`Request failed (${response.status})`);return data}
async function repository(){
 const url=params.get('url');if(!url)throw new Error('Repository URL is missing.');
 const history=await json('/v1/prints?'+new URLSearchParams({repository:url}));
 document.title=history.Repository+' · Source Bound';el('h1',history.Repository);const description=el('p','');
 json('/v1/repositories/about?'+new URLSearchParams({url})).then(data=>description.textContent=data.description||'').catch(()=>{});
 link('View on GitHub',history.RepositoryURL);
 el('h2','Print history');if(!history.Prints?.length)el('p','No PDFs have been generated yet. Create your first edition below.');
 if(history.Prints?.length){
  const list=el('ul');list.className='print-history';
  const dateFormat=new Intl.DateTimeFormat(undefined,{year:'numeric',month:'short',day:'numeric',hour:'numeric',minute:'2-digit',timeZoneName:'short'});
  for(const run of history.Prints){
   const item=el('li',undefined,list);const id=run.URL.split('/').pop();
   if(run.SHA)commitBadge(run.SHA,item,true);
   const content=el('span',undefined,item);
   const edition=run.Edition==='full'?'Full Edition':'Source Edition';
   const status=(run.Status||'').replace(/^./,letter=>letter.toUpperCase());
   const entry=link(`${edition} · ${status} · `,`snapshot.html?id=${encodeURIComponent(id)}`,content);
   const date=new Date(run.Timestamp);
   const time=el('time',Number.isNaN(date.getTime())?run.Date:dateFormat.format(date),entry);
   if(!Number.isNaN(date.getTime()))time.dateTime=date.toISOString();
   if(run.SHA){el('span',' · ',content);const sha=el('code',shortSHA(run.SHA),content);sha.title=run.SHA.toLowerCase()}
  }
 }
 el('h2','Generate PDFs');const form=el('form');
 form.innerHTML=`
  <label>Edition <select name="edition"><option value="source">Source Edition</option><option value="full">Full Repository</option></select></label>
  <details class="edition-help">
   <summary>Which edition should I choose?</summary>
   <p><strong>Source Edition</strong> focuses on source code and essential documentation. It usually produces fewer pages by omitting tests, vendored dependencies, CI configuration, build output, and supplementary documentation. Use “Customize source edition” below to include or exclude specific files.</p>
   <p><strong>Full Repository</strong> includes all printable text files from the snapshot, including tests, documentation, and vendored dependencies. It may produce more volumes.</p>
   <p>Both editions skip binary files and symlinks, and include the license and notices section in every volume.</p>
  </details>
  <details id="source-overrides"><summary>Customize source edition</summary><label>Always include (one path per line)<textarea name="include"></textarea></label><label>Always exclude (one path per line)<textarea name="exclude"></textarea></label></details>
  <button>Generate PDFs</button><p role="status"></p>`;
 form.querySelector('[name=edition]').addEventListener('change',event=>{form.querySelector('#source-overrides').hidden=event.target.value==='full'});
 const status=form.querySelector('[role=status]');let head;
 const lookup=()=>json('/v1/repositories/lookup?'+new URLSearchParams({url}));const current=el('p','Loading current commit…');
 lookup().then(data=>{head=data.currentSha;current.textContent=`Current commit on ${data.branch}: `;commitBadge(data.currentSha,current)}).catch(error=>current.textContent=error.message);
 form.addEventListener('submit',async event=>{event.preventDefault();const button=form.querySelector('button');button.disabled=true;status.textContent='Queuing snapshot…';try{const values=new FormData(form);const submission={repositoryUrl:url,edition:values.get('edition'),expectedSha:head||(await lookup()).currentSha};if(submission.edition==='source'){submission.includePaths=values.get('include').split(/\r?\n/).map(s=>s.trim()).filter(Boolean);submission.excludePaths=values.get('exclude').split(/\r?\n/).map(s=>s.trim()).filter(Boolean)}const job=await json('/v1/repositories',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(submission)});location.href='snapshot.html?id='+encodeURIComponent(job.id)}catch(error){head=undefined;status.textContent=error.message}finally{button.disabled=false}});
}
async function snapshot(){
 const id=params.get('id');if(!id)throw new Error('Snapshot ID is missing.');
 const job=await json('/v1/repositories/'+encodeURIComponent(id)+'/view');app.replaceChildren();document.title=job.repository+' · Source Bound';
 el('h1',job.repository);link('Repository page','repository.html?'+new URLSearchParams({url:job.repositoryUrl}));el('h2',job.status==='ready'?'PDFs ready':job.status==='failed'?'Could not generate PDFs':job.status==='running'?'Generating PDFs…':'Queued');
 if(job.error)el('p',job.error);if(job.licenseMessage)el('p',job.licenseMessage);
 if(job.commitSha)commitBadge(job.commitSha,el('p','Commit: '));
 for(const volume of job.volumes||[]){const p=el('p');if(volume.pdfUrl)link(`Download volume ${volume.number} · ${volume.pages} pages`,API+volume.pdfUrl,p);else p.textContent=`Volume ${volume.number} · ${volume.pages} pages`}
 if(job.pdfUrl)link('Download PDF',API+job.pdfUrl);
 if(job.printFileCount){const details=el('details');el('summary','Production PDFs',details);for(let n=1;n<=job.printFileCount;n++){const p=el('p',`Volume ${n}: `,details);link('Interior',`${API}/repositories/${encodeURIComponent(id)}/print-files/${n}/interior.pdf`,p);el('span',' · ',p);link('Cover',`${API}/repositories/${encodeURIComponent(id)}/print-files/${n}/cover.pdf`,p)}}
 if(job.checkoutAvailable){el('h2','Test print checkout');el('p',job.checkoutPrice+' per volume before tax');const form=el('form');form.method='POST';form.action=API+'/repositories/'+encodeURIComponent(id)+'/checkout';
 if(job.quoteShipping){const fields=el('fieldset',undefined,form);el('legend','US shipping address',fields);for(const [name,label,required,maxLength] of [['name','Name',true,100],['phone','Phone',true,25],['line1','Address',true,150],['line2','Apartment or unit',false,150],['city','City',true,100],['state','State abbreviation',true,2],['zip','ZIP code',true,10]]){const labelEl=el('label',label,fields),input=el('input',undefined,labelEl);input.name='shipping_'+name;input.required=required;input.maxLength=maxLength}}
 const button=(text,value)=>{const b=el('button',text,form);b.name='selection';b.value=value;return b};
 if(job.volumes?.length){button('Buy volume 1','first');button(`Buy all ${job.volumes.length} volumes`,'all');const field=el('fieldset',undefined,form);el('legend','Choose volumes',field);for(const volume of job.volumes){const label=el('label','Volume '+volume.number,field);const checkbox=el('input',undefined,label);checkbox.type='checkbox';checkbox.name='volume';checkbox.value=volume.number}button('Buy selected volumes','selected')}else button('Continue to checkout','all');
 }
 if(job.omittedFiles?.length){const details=el('details');el('summary',`${job.omittedFiles.length} omitted files`,details);for(const file of job.omittedFiles)el('p',file,details)}
 if(job.status==='queued'||job.status==='running')setTimeout(()=>snapshot().catch(error=>el('p',error.message)),3000);
}
async function order(){const id=params.get('id');if(!id)throw new Error('Order ID is missing.');const data=await json('/v1/orders/'+encodeURIComponent(id));app.replaceChildren();el('h1','Your order');el('h2',data.Status);el('p',data.Repository);el('p','Volumes: '+(data.Volumes?.join(', ')||'1'));for(const field of ['Subtotal','Shipping','Tax','Total'])if(data[field])el('p',field+': '+data[field]);link('View snapshot','snapshot.html?id='+encodeURIComponent(data.Snapshot));if(data.Refresh)setTimeout(()=>order().catch(error=>el('p',error.message)),10000)}
const page=document.body.dataset.page;({repository,snapshot,order}[page]||(()=>Promise.reject(new Error('Unknown page'))))().catch(error=>el('p',error.message));
