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
async function json(path,options){
 const response=await fetch(API+path,options);
 const data=await response.json().catch(()=>null);
 if(!response.ok||!data){
  const retryAfter=Number(response.headers.get('Retry-After'));
  if(response.status===429&&path==='/v1/repositories'&&Number.isFinite(retryAfter)&&retryAfter>0){
   const retryTime=new Date(Date.now()+retryAfter*1000).toLocaleTimeString(undefined,{hour:'numeric',minute:'2-digit'});
   throw new Error(`PDF generation limit reached. Try again at ${retryTime}.`);
  }
  throw new Error(data?.message||`Request failed (${response.status})`);
 }
 return data;
}
function showRepositoryDescription(url){
 if(new URL(url).pathname.toLowerCase().endsWith('.zip'))return;
 const description=el('p');
 description.hidden=true;
 json('/v1/repositories/about?'+new URLSearchParams({url})).then(data=>{
  if(!data.description)return;
  description.textContent=data.description;
  description.hidden=false;
 }).catch(()=>{});
}
async function repository(){
 const url=params.get('url');if(!url)throw new Error('Repository URL is missing.');
 const history=await json('/v1/prints?'+new URLSearchParams({repository:url}));
 document.title=history.Repository+' · Source Bound';el('h1',history.Repository);
 showRepositoryDescription(history.RepositoryURL);
 const archive = new URL(history.RepositoryURL).pathname.toLowerCase().endsWith('.zip');
 link(archive ? 'Download source ZIP' : 'View on GitHub',history.RepositoryURL);
 el('h2','Print an existing book from this repository');
 const approved=history.Prints?.filter(run=>run.Status==='ready'&&!run.LicenseReviewRequired)||[];
 if(approved.length){
  el('p','Choose an approved edition below to order a printed copy. You can print an existing edition without creating another snapshot.');
  const featured=approved[0];
  const card=el('section');card.className='featured-existing-print';
  const edition=featured.Edition==='full'?'Full Repository':'Source Edition';
  el('h3',edition,card);
  const linkPrint=link('View this book and print options',featured.URL.replace(/^\//,''),card);linkPrint.className='button-link';
  const date=new Date(featured.Timestamp);if(!Number.isNaN(date.getTime()))el('p',`Created ${new Intl.DateTimeFormat(undefined,{year:'numeric',month:'short',day:'numeric'}).format(date)}${featured.Volumes?` · ${featured.Volumes} ${featured.Volumes===1?'volume':'volumes'}`:''}`,card);
  const others=history.Prints.filter(run=>run!==featured);
  if(others.length){const details=el('details');details.className='other-print-runs';el('summary','See other print runs',details);const list=el('ul',undefined,details);list.className='print-history';for(const run of others){const item=el('li',undefined,list);const runEdition=run.Edition==='full'?'Full Repository':'Source Edition';const status=run.LicenseReviewRequired?'Awaiting license review':(run.Status||'').replace(/^./,c=>c.toUpperCase());const a=link(`${runEdition} · ${status} · ${run.Date}`,run.URL.replace(/^\//,''),item);}}
 }else if(history.Prints?.length){
  const readyReview=history.Prints.some(run=>run.Status==='ready'&&run.LicenseReviewRequired);
  const running=history.Prints.some(run=>run.Status==='queued'||run.Status==='running');
  const failed=history.Prints.length>0&&history.Prints.every(run=>run.Status==='failed');
  el('p',readyReview?'Print editions are awaiting license review. They’ll appear here as available books once approved.':running?'Print editions are currently generating. Check back here when they’re ready.':failed?'All previous print runs failed to generate. You can try creating a new edition below.':'No approved print editions are available yet. Check a previous run’s status below.');
  const details=el('details');el('summary','See print run status',details);const list=el('ul',undefined,details);list.className='print-history';for(const run of history.Prints){const item=el('li',undefined,list);const runEdition=run.Edition==='full'?'Full Repository':'Source Edition';const status=run.LicenseReviewRequired?'Awaiting license review':(run.Status||'').replace(/^./,c=>c.toUpperCase());link(`${runEdition} · ${status} · ${run.Date}`,run.URL.replace(/^\//,''),item);}
 }else el('p','No print runs exist for this repository yet. Create the first edition below; once it’s ready and approved, you can order it here.');
 const createDetails=el('details');createDetails.open=!history.Prints?.length;createDetails.className='create-new-edition';el('summary','Create a new edition',createDetails);el('p','Choose which files to include, then generate print-ready PDFs. A new edition captures the current repository version as a fresh snapshot.',createDetails);const form=el('form',undefined,createDetails);
 form.innerHTML=`
  <label>Choose what to include <select name="edition"><option value="source">Source Edition — code and essential documentation (recommended)</option><option value="full">Full Repository — all printable text files</option></select></label>
  <details class="edition-help">
   <summary>Which edition should I choose?</summary>
   <p><strong>Source Edition</strong> focuses on source code and essential documentation. It usually produces fewer pages by omitting tests, vendored dependencies, CI configuration, build output, and supplementary documentation. This is a good starting point for most projects.</p>
   <p><strong>Full Repository</strong> includes all printable text files from the snapshot, including tests, documentation, and vendored dependencies. It may produce more volumes.</p>
   <p>Both editions skip binary files and symlinks, and include the license and notices section in every volume.</p>
  </details>
  <details id="source-overrides"><summary>Optional: customize files in the Source Edition</summary><p>Most people can leave these settings unchanged. Enter one repository path per line.</p><label>Always include<textarea name="include" placeholder="docs/guide.md"></textarea></label><label>Always exclude<textarea name="exclude" placeholder="src/generated/"></textarea></label></details>
  <p data-current-commit>Loading the version to capture…</p>
  <p class="license-note">Some projects need a license review before PDFs can be downloaded or printed. We’ll show the review status after generation.</p>
  <button>Create print-ready PDFs</button><p role="status" aria-live="polite"></p>`;
 form.querySelector('[name=edition]').addEventListener('change',event=>{form.querySelector('#source-overrides').hidden=event.target.value==='full'});
 const status=form.querySelector('[role=status]');let head;
 const lookup=()=>json('/v1/repositories/lookup?'+new URLSearchParams({url}));const current=form.querySelector('[data-current-commit]');
 if (archive) current.textContent = 'Version to capture: the ZIP archive you provided (its checksum will be recorded).';
 else lookup().then(data=>{head=data.currentSha;current.textContent=`Version to capture: current commit on ${data.branch} `;commitBadge(data.currentSha,current);const explain=el('small','. This identifies the exact version included in the book.',current)}).catch(error=>current.textContent=error.message);
 form.addEventListener('submit',async event=>{event.preventDefault();const button=form.querySelector('button');button.disabled=true;status.textContent='Queuing snapshot…';try{const values=new FormData(form);const submission={repositoryUrl:url,edition:values.get('edition'),expectedSha:archive?undefined:head||(await lookup()).currentSha};if(submission.edition==='source'){submission.includePaths=values.get('include').split(/\r?\n/).map(s=>s.trim()).filter(Boolean);submission.excludePaths=values.get('exclude').split(/\r?\n/).map(s=>s.trim()).filter(Boolean)}const job=await json('/v1/repositories',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(submission)});location.href='snapshot.html?id='+encodeURIComponent(job.id)}catch(error){head=undefined;status.textContent=error.message}finally{button.disabled=false}});
}
async function snapshot(){
 const id=params.get('id');if(!id)throw new Error('Snapshot ID is missing.');
 const job=await json('/v1/repositories/'+encodeURIComponent(id)+'/view');app.replaceChildren();document.title=job.repository+' · Source Bound';
 el('h1',job.repository);
 showRepositoryDescription(job.repositoryUrl);
 link('Repository page','repository.html?'+new URLSearchParams({url:job.repositoryUrl}));
 const hasDownloads = job.printFileCount > 0;
 const status = {ready:'PDFs ready', failed:'Could not generate PDFs', running:'Generating PDFs…', queued:'Queued'};
 if(job.licenseReviewRequired)el('h2','License review needed before downloads');
 else if(job.status !== 'ready' || !hasDownloads)el('h2',status[job.status] || 'Queued');
 if(job.status==='queued'||job.status==='running')el('p',job.status==='queued'?'Your snapshot is in the queue. This page will update automatically when PDF generation starts.':'We’re formatting the selected files into print-ready volumes. This page will update automatically when they’re ready.');
 if(job.status==='ready'&&hasDownloads&&!job.licenseReviewRequired){const ready=el('p',job.checkoutAvailable?'Ready to print. This edition is available to download and order.':'This edition is available to download.');ready.className='ready-status';}
 if(job.error)el('p',job.error);
 const editionInfo=el('section');editionInfo.className='edition-info';el('h2','About this edition',editionInfo);
 if(job.commitSha){const archive=new URL(job.repositoryUrl).pathname.toLowerCase().endsWith('.zip');const version=el('p',undefined,editionInfo);version.className='edition-version';version.append(archive?'Archive checksum ':'Code version ');commitBadge(job.commitSha,version);if(!archive){const match=job.repositoryUrl.match(/^https:\/\/github\.com\/([^/]+\/[^/]+)/i);if(match){version.append(' · ');const commitLink=link('View commit on GitHub',`https://github.com/${match[1]}/commit/${job.commitSha}`,version);commitLink.target='_blank';commitLink.rel='noopener noreferrer'}}}
 if(job.licenseId)el('p','License: '+job.licenseId,editionInfo);
 if(hasDownloads){const totalPages=(job.printPageCounts||[]).reduce((sum,pages)=>sum+(Number(pages)||0),0);el('p',`${job.printFileCount} ${job.printFileCount===1?'volume':'volumes'} · ${totalPages} pages`,editionInfo).className='book-summary';}
 if(job.licenseReviewRequired){
  el('p',job.licenseMessage||'We need to review the project’s license before its PDFs can be downloaded or printed. This helps confirm the code can be distributed in book form.');
  if(job.licenseStatus==='missing'){
   const help=el('p','If you own the project, add a license granting the intended permissions and generate a new snapshot. ');
   link('GitHub’s guide to adding a license', 'https://docs.github.com/en/communities/setting-up-your-project-for-healthy-contributions/adding-a-license-to-a-repository',help);
  }
 }
 if(hasDownloads){
  const downloads=el('section');downloads.className='pdf-downloads';el('h2','Review the PDFs',downloads);el('p','The interior contains the source listings, contents, and recovery instructions. Each PDF opens in a new tab.',downloads);
  const list=el('ul',undefined,downloads);
  list.className='volume-downloads';
  for(let number=1;number<=job.printFileCount;number++){
   const pages=job.printPageCounts?.[number-1];
   const row=el('li',`Volume ${number}${pages ? ' · '+pages+' pages' : ''} · `,list);
   const base=`${API}/repositories/${encodeURIComponent(id)}/print-files/${number}`;
   const interior=link('View interior PDF',base+'/interior.pdf',row);interior.setAttribute('aria-label',`View volume ${number} interior PDF`);interior.target='_blank';interior.rel='noopener noreferrer';
   row.append(' · ');
   const cover=link('View cover PDF',base+'/cover.pdf',row);cover.setAttribute('aria-label',`View volume ${number} cover PDF`);cover.target='_blank';cover.rel='noopener noreferrer';
  }
 }
 if(job.checkoutAvailable){const orderSection=el('section');orderSection.className='order-callout';el('h2','Order a printed copy',orderSection);el('p','Choose your volumes and print options, then review your price. Printed orders ship to U.S. addresses.',orderSection);link('Choose print options','checkout.html?id='+encodeURIComponent(id),orderSection).className='button-link'}
 if(job.omittedFiles?.length){const details=el('details');el('summary',`${job.omittedFiles.length} omitted files`,details);for(const file of job.omittedFiles)el('p',file,details)}
 if(job.status==='queued'||job.status==='running')setTimeout(()=>snapshot().catch(error=>el('p',error.message)),3000);
}
async function order(){const id=params.get('id');const token=new URLSearchParams(location.hash.slice(1)).get('token');if(!id||!token)throw new Error('Open the private order link from checkout.');const data=await json('/v1/orders/'+encodeURIComponent(id),{headers:{Authorization:'Bearer '+token}});app.replaceChildren();el('h1','Your order');el('h2',data.Status);el('p',data.Repository);el('p','Volumes: '+(data.Volumes?.join(', ')||'1'));if(data.PrintOption)el('p',data.PrintOption);el('p','Copies of each volume: '+(data.Copies||1));for(const field of ['Subtotal','Shipping','Tax','Total'])if(data[field])el('p',field+': '+data[field]);link('View snapshot','snapshot.html?id='+encodeURIComponent(data.Snapshot));if(data.Refresh)setTimeout(()=>order().catch(error=>el('p',error.message)),10000)}
const page=document.body.dataset.page;(page==='checkout'?checkoutPage:({repository,snapshot,order}[page]||(()=>Promise.reject(new Error('Unknown page')))))().catch(error=>el('p',error.message));
