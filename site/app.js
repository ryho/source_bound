const API = (window.SOURCEBOUND_API || (location.protocol === 'file:' ? 'http://127.0.0.1:8098' : location.origin)).replace(/\/$/, '');
const app = document.querySelector('#app');
const params = new URLSearchParams(location.search);
let analyticsQuery;
function trackPageview(title, query) {
 if (analyticsQuery) return;
 analyticsQuery = query;
 const send = () => window.umami?.track(payload => ({...payload, title: title || document.title}));
 if (window.umami) send();
 else document.addEventListener('DOMContentLoaded', send, {once:true});
}
function trackSnapshotPageview(title) {
 const query = new URLSearchParams();
 const id = params.get('id');
 if (id) {
  query.set('id', id);
  if (title) query.set('bookTitle', title);
 }
 trackPageview(title, query);
}
function trackPageUrl(type, payload) {
 if (type !== 'event' || !payload.url) return payload;
 const url = new URL(payload.url, location.href);
 url.search = analyticsQuery?.toString() || '';
 return {...payload, url: url.pathname + url.search};
}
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
  if(response.status===429&&path==='/v1/snapshots'&&Number.isFinite(retryAfter)&&retryAfter>0){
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
function coverPicker(form, history, archive) {
 const field = form.querySelector('.cover-picker');
 const preview = field.querySelector('svg');
 const sample = form.querySelector('.cover-sample');
 for (let i=0; i<36; i++) {
  const ring = document.createElementNS('http://www.w3.org/2000/svg', 'ellipse');
  ring.setAttribute('rx', '143');
  ring.setAttribute('ry', '52');
  ring.setAttribute('transform', 'rotate(' + (i*5) + ')');
  sample.append(ring);
 }
 const choices = field.querySelector('.cover-choices');
 const selected = Object.hasOwn(coverPalette, history.defaultCoverColor) ? history.defaultCoverColor : 'forest';
 preview.style.background = coverPalette[selected][1];
 for (const [value, [label, color]] of Object.entries(coverPalette)) {
  const option = el('label', undefined, choices);
  const input = el('input', undefined, option);
  input.type = 'radio';
  input.name = 'coverColor';
  input.value = value;
  input.checked = value === selected;
  input.style.setProperty('--cover', color);
  option.append(label);
  input.addEventListener('change', () => { preview.style.background = color; });
 }
 const url = new URL(history.repositoryUrl);
 const owner = archive ? url.host : history.repository.split('/')[0];
 const name = archive ? url.pathname.split('/').pop() : history.repository.slice(owner.length + 1);
 setCoverTitle(preview, owner, name);
 if (archive) {
  field.querySelector('small').textContent = 'Sample ornament. The ZIP checksum determines the final pattern.';
 }
 return data => {
  if (data.ornamentPath) {
   preview.querySelector('.cover-sample').remove();
   preview.querySelector('.cover-ornament').setAttribute('d', data.ornamentPath);
   field.querySelector('small').textContent = 'First volume preview. Each volume has its own ornament.';
  }
  if (data.commitDate) preview.querySelector('.cover-date').textContent =
   new Date(data.commitDate).toLocaleString('en-US', {month:'long', year:'numeric', timeZone:'UTC'}).toUpperCase();
 };
}

function editionTitle(run) {
 return run.edition === 'full' ? 'Full Repository' : 'Source Edition';
}

function editionName(run) {
 const edition = editionTitle(run);
 const color = coverPalette[run.coverColor];
 return color ? edition + ' · ' + color[0] : edition;
}

async function repository(){
 const url=params.get('url');if(!url)throw new Error('Repository URL is missing.');
 const history=await json('/v1/prints?'+new URLSearchParams({repository:url}));
 const heading=el("h1",history.repository);
 document.title=history.repository+' · Source Bound';
 if(history.repositoryDescription == null) showRepositoryDescription(history.repositoryUrl);
 else if(history.repositoryDescription) el('p',history.repositoryDescription);
 const sourceUrl = new URL(history.repositoryUrl);
 const archive = history.repository.startsWith('https://');
 const repo = archive ? sourceUrl.host + sourceUrl.pathname : history.repository.toLowerCase();
 trackPageview(repo, new URLSearchParams({repo}));
 link(archive ? 'Download source ZIP' : 'View on GitHub',history.repositoryUrl);
 el('h2','Print an existing book from this repository');
 const approved=history.prints?.filter(run=>run.status==='ready'&&!run.licenseReviewRequired)||[];
 if(approved.length){
  el('p','Choose an approved edition below to order a printed copy. You can print an existing edition without creating another snapshot.');
  const featured=approved[0];
  const card=el('section');card.className='featured-existing-print';
  const edition=editionName(featured);
  el('h3',edition,card);
  const linkPrint=link('View this book and print options',featured.url.replace(/^\//,''),card);linkPrint.className='button-link';
  const date=new Date(featured.timestamp);if(!Number.isNaN(date.getTime()))el('p',`Created ${new Intl.DateTimeFormat(undefined,{year:'numeric',month:'short',day:'numeric'}).format(date)}${featured.volumes?` · ${featured.volumes} ${featured.volumes===1?'volume':'volumes'}`:''}`,card);
  showFrontCover(card, featured.coverPreview, linkPrint.href);
  const others=history.prints.filter(run=>run!==featured);
  if(others.length){const details=el('details');details.className='other-print-runs';el('summary','See other print runs',details);const list=el('ul',undefined,details);list.className='print-history';for(const run of others){const item=el('li',undefined,list);const runEdition=editionName(run);const status=run.licenseReviewRequired?'Awaiting license review':(run.status||'').replace(/^./,c=>c.toUpperCase());const a=link(`${runEdition} · ${status} · ${run.date}`,run.url.replace(/^\//,''),item);}}
 }else if(history.prints?.length){
  const readyReview=history.prints.some(run=>run.status==='ready'&&run.licenseReviewRequired);
  const running=history.prints.some(run=>run.status==='queued'||run.status==='running');
  const failed=history.prints.length>0&&history.prints.every(run=>run.status==='failed');
  el('p',readyReview?'Print editions are awaiting license review. They’ll appear here as available books once approved.':running?'Print editions are currently generating. Check back here when they’re ready.':failed?'All previous print runs failed to generate. You can try creating a new edition below.':'No approved print editions are available yet. Check a previous run’s status below.');
  const details=el('details');el('summary','See print run status',details);const list=el('ul',undefined,details);list.className='print-history';for(const run of history.prints){const item=el('li',undefined,list);const runEdition=editionName(run);const status=run.licenseReviewRequired?'Awaiting license review':(run.status||'').replace(/^./,c=>c.toUpperCase());link(`${runEdition} · ${status} · ${run.date}`,run.url.replace(/^\//,''),item);}
 }else el('p','No print runs exist for this repository yet. Create the first edition below; once it’s ready and approved, you can order it here.');
 const createDetails=el('details');createDetails.open=!history.prints?.length;createDetails.className='create-new-edition';el('summary','Create a new edition',createDetails);el('p','Choose which files to include, then generate print-ready PDFs. A new edition captures the current repository version as a fresh snapshot.',createDetails);const form=el('form',undefined,createDetails);
 form.innerHTML=`
  <label>Choose what to include <select name="edition"><option value="source">Source Edition — code and essential documentation (recommended)</option><option value="full">Full Repository — all printable text files</option></select></label>
  <details class="edition-help">
   <summary>Which edition should I choose?</summary>
   <p><strong>Source Edition</strong> focuses on source code and essential documentation. It usually produces fewer pages by omitting tests, vendored dependencies, CI configuration, build output, and supplementary documentation. This is a good starting point for most projects.</p>
   <p><strong>Full Repository</strong> includes all printable text files from the snapshot, including tests, documentation, and vendored dependencies. It may produce more volumes.</p>
   <p>Both editions skip binary files and symlinks, and include the license and notices section in every volume.</p>
  </details>
  <details id="source-overrides"><summary>Optional: customize files in the Source Edition</summary><p>Most people can leave these settings unchanged. Enter one repository path per line.</p><label>Always include<textarea name="include" placeholder="docs/guide.md"></textarea></label><label>Always exclude<textarea name="exclude" placeholder="src/generated/"></textarea></label></details>
  <fieldset class="cover-picker">
   <legend>Cover color</legend>
   <div class="cover-layout">
    ${coverSVG('picker')}
    <div><div class="cover-choices"></div><small>Sample ornament. The same color applies to every volume.</small></div>
   </div>
  </fieldset>
  ${archive ? '' : '<p data-current-commit>Loading the version to capture…</p>'}
  <p class="license-note">Some projects need a license review before PDFs can be downloaded or printed. We’ll show the review status after generation.</p>
  <button>Create print-ready PDFs</button><p role="status" aria-live="polite"></p>`;
 form.querySelector('[name=edition]').addEventListener('change',event=>{form.querySelector('#source-overrides').hidden=event.target.value==='full'});
 const updatePreview = coverPicker(form, history, archive);
 const status=form.querySelector('[role=status]');let head;
 const lookup=()=>json('/v1/repositories/lookup?'+new URLSearchParams({url}));const current=form.querySelector('[data-current-commit]');
 if (archive) {
  const label=document.createElement('label');
  label.textContent='Book title';
  const input=document.createElement('input');
  Object.assign(input,{name:'bookTitle',required:true,maxLength:80});
  label.append(input);
  form.prepend(label);
  const preview=form.querySelector('.cover-picker svg');
  const updateTitle=()=>{
   input.setCustomValidity(input.value.trim()?'':'Enter a book title.');
   setCoverTitle(preview,new URL(history.repositoryUrl).host,input.value);
  };
  input.addEventListener('input',updateTitle);
  status.textContent='Finding a suggested title…';
  const suggestion=new URLSearchParams(location.hash.slice(1)).get('bookTitle');
  const existing=history.prints?.find(run=>run.coverPreview)?.coverPreview?.name;
  const title=suggestion||existing;
  const suggested=title?Promise.resolve({bookTitle:title}):lookup();
  suggested.then(data=>{
   if(!input.value) input.value=data.bookTitle;
   heading.textContent=data.bookTitle;
   document.title=data.bookTitle+' · Source Bound';
   updateTitle();
   status.textContent='';
  }).catch(error=>status.textContent=error.message);
 }
 if (!archive) lookup().then(data=>{head=data.currentSha;updatePreview(data);current.textContent=`Version to capture: current commit on ${data.branch} `;commitBadge(data.currentSha,current);const explain=el('small','. This identifies the exact version included in the book.',current)}).catch(error=>current.textContent=error.message);
 form.addEventListener('submit',async event=>{event.preventDefault();const button=form.querySelector('button');button.disabled=true;status.textContent='Queuing snapshot…';try{const values=new FormData(form);const submission={repositoryUrl:url,bookTitle:archive?values.get("bookTitle").trim():undefined,coverColor:values.get('coverColor'),edition:values.get('edition'),expectedSha:archive?undefined:head||(await lookup()).currentSha};if(submission.edition==='source'){submission.includePaths=values.get('include').split(/\r?\n/).map(s=>s.trim()).filter(Boolean);submission.excludePaths=values.get('exclude').split(/\r?\n/).map(s=>s.trim()).filter(Boolean)}const job=await json('/v1/snapshots',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(submission)});location.href='snapshot.html?id='+encodeURIComponent(job.id)}catch(error){head=undefined;status.textContent=error.message}finally{button.disabled=false}});
}
function showLicenseReview(view) {
 const {job}=view;
 const review=el('section');
 review.className='license-review';
 review.innerHTML=`<p>Open-source doesn't automatically mean "print and resell without checking." It can still have restrictions on copying, distribution, and commercial use. Source Bound reads license metadata and embeds the right notices in the book. If the terms are missing, ambiguous, or conflicting, the snapshot gets held for manual review before PDFs or prints can go through.</p>
<p><strong>If you’re waiting on a review:</strong> <a href="contact.html">Reach out</a> if I haven’t cleared it within a few days.</p>
<p><strong>If you maintain the repo:</strong> Clean up the license setup and resubmit. A single top-level <code>LICENSE</code> file is easiest (subdirectory <code>LICENSE</code> files are fine too, as long as every file matches an accepted license with no extra comments or headings). <a href="https://docs.github.com/en/communities/setting-up-your-project-for-healthy-contributions/adding-a-license-to-a-repository">GitHub can generate one for you.</a></p>
<p><strong>Accepted licenses:</strong> <code>AGPL-3.0</code>, <code>AGPL-3.0-only</code>, <code>GPL-2.0</code>, <code>GPL-3.0</code>, <code>MIT</code>, <code>BSD-2-Clause</code>, <code>BSD-3-Clause</code>, <code>BSD-4-Clause</code>, <code>Apache-2.0</code>, <code>ISC</code>, <code>MIT-0</code>, <code>LicenseRef-MITNC-1.0</code>, <code>Zlib</code>, <code>PostgreSQL</code>, <code>Python-2.0</code>, <code>Artistic-2.0</code>, <code>CC0-1.0</code>, <code>Unlicense</code>, and <code>0BSD</code>.</p>`;
 if(view.approvalEmailAvailable) approvalEmailForm(job.id,review.querySelector('p:nth-child(2)'));
 const issue=job.licenseId || ({
  missing:'No license found',
  unverified:'No license check available',
  review:'Unrecognized or conflicting license terms'
 })[job.licenseStatus] || 'License needs review';
 const result=el('p',undefined,review);
 el('strong','Detected license issue: ',result);
 el('code',issue,result);
}

function approvalEmailForm(id,before) {
 const form=document.createElement('form');
 before.before(form);
 form.className='approval-email';
 const prompt=el('p',"Get notified if this book's license is approved",form);
 const label=el('label','Email address',form);
 const input=el('input',undefined,label);
 Object.assign(input,{type:'email',autocomplete:'email',required:true,maxLength:254});
 const button=el('button','Email me if approved',form);
 const status=el('p',undefined,form);
 status.setAttribute('role','status');
 form.addEventListener('submit',async event=>{
  event.preventDefault();
  button.disabled=true;
  status.textContent='Saving your request…';
  try {
   const response=await fetch(API+'/v1/snapshots/'+encodeURIComponent(id)+'/approval-email',{
    method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({email:input.value.trim()})
   });
   if(!response.ok) throw new Error((await response.json()).message||'Could not save your request.');
   prompt.remove();
   label.remove();
   button.remove();
   status.textContent='We’ll email you if this book is approved.';
  } catch(error) {
   status.textContent=error.message;
   button.disabled=false;
  }
 });
}

async function snapshot(){
 const id=params.get('id');if(!id)throw new Error('Snapshot ID is missing.');
 const view=await json('/v1/snapshots/'+encodeURIComponent(id)+'/view');
 const {job}=view;app.replaceChildren();const title=job.bookTitle||view.repository;document.title=title+' · Source Bound';
 trackSnapshotPageview(title);
 const heading=el('h1',editionTitle(job));
 heading.className='snapshot-heading';
 const archive=new URL(job.repositoryUrl).pathname.toLowerCase().endsWith('.zip');
 if(/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/i.test(job.commitSha)){
  heading.append(' · ');
  commitBadge(job.commitSha,heading);
 }
 if(job.status==='ready' && job.finishedAt){
  const generated=new Date(job.finishedAt);
  if(!Number.isNaN(generated.getTime())){
   const date=el('time',generated.toLocaleDateString(undefined,{dateStyle:'long'}));
   date.dateTime=job.finishedAt;
   date.className='snapshot-date';
   date.prepend('Generated ');
  }
 }
 const repositoryLink=link(job.bookTitle||view.repository,'repository.html?'+new URLSearchParams({url:job.repositoryUrl}));
 repositoryLink.className='snapshot-repository';
 if(view.repositoryDescription)el('p',view.repositoryDescription);
 const hasDownloads = view.printFileCount > 0;
 const status = {ready:'PDFs ready', failed:'Could not generate PDFs', running:'Generating PDFs…', queued:'Queued'};
 if(view.licenseReviewRequired)el('h2','License review needed before downloads');
 else if(job.status !== 'ready' || !hasDownloads)el('h2',status[job.status] || 'Queued');
 if(job.status==='queued'||job.status==='running')el('p',job.status==='queued'?'Your snapshot is in the queue. This page will update automatically when PDF generation starts.':'We’re formatting the selected files into print-ready volumes. This page will update automatically when they’re ready.');
 if(job.status==='ready'&&hasDownloads&&!view.licenseReviewRequired){const ready=el('p',view.checkoutAvailable?'Ready to print. This edition is available to download or purchase.':'This edition is available to download.');ready.className='ready-status';}
 if(job.error)el('p',job.error);
 if(view.licenseReviewRequired){
  showLicenseReview(view);
 } else {
  const editionInfo=el('section');editionInfo.className='edition-info';
  const headingRow=el('div',undefined,editionInfo);headingRow.className='edition-heading';
  el('h2','About this edition',headingRow);
  const details=el('div',undefined,editionInfo);details.className='edition-details';
  details.append(repositoryLink);
  if(view.featured){
   const badge=link('Featured','featured.html',headingRow);
   badge.className='featured-badge';
   const star=document.createElement('span');
   star.textContent='★ ';
   star.setAttribute('aria-hidden','true');
   badge.prepend(star);
  }
  if(job.commitSha && !archive){
   const match=job.repositoryUrl.match(/^https:\/\/github\.com\/([^/]+\/[^/]+)/i);
   if(match){
    const commitLink=link('View commit on GitHub',`https://github.com/${match[1]}/commit/${job.commitSha}`,details);
    commitLink.target='_blank';
    commitLink.rel='noopener noreferrer';
   }
  }
  if(job.licenseId)el('p','License: '+job.licenseId,details);
  if(hasDownloads){const totalPages=(view.printPageCounts||[]).reduce((sum,pages)=>sum+(Number(pages)||0),0);el('p',`${view.printFileCount} ${view.printFileCount===1?'volume':'volumes'} · ${totalPages} pages`,details).className='book-summary';}
  if(coverPalette[job.coverColor])el('p',coverPalette[job.coverColor][0]+' Library cover',details);
  if (hasDownloads) showFrontCover(editionInfo, view.coverPreview, `${API}/repositories/${encodeURIComponent(id)}/print-files/1/cover.pdf`, true);
  if(hasDownloads){
   const downloads=el('div',undefined,editionInfo);downloads.className='pdf-downloads';el('h3','Review the PDFs',downloads);
   if(!view.featured)el('p','Please review the PDFs before ordering. This book was generated automatically, and it has not been manually reviewed. No refunds are available for delivered printed copies.',downloads);
   if(view.featured)el('p','The interior contains the source code and recovery instructions. Each PDF opens in a new tab.',downloads);
   const list=el('ul',undefined,downloads);
   list.className='volume-downloads';
   for(let number=1;number<=view.printFileCount;number++){
    const pages=view.printPageCounts?.[number-1];
    const row=el('li',`Volume ${number}${pages ? ' · '+pages+' pages' : ''} · `,list);
    const base=`${API}/repositories/${encodeURIComponent(id)}/print-files/${number}`;
    const interior=link('View interior PDF',base+'/interior.pdf',row);interior.setAttribute('aria-label',`View volume ${number} interior PDF`);interior.target='_blank';interior.rel='noopener noreferrer';
    row.append(' · ');
    const cover=link('View cover PDF',base+'/cover.pdf',row);cover.setAttribute('aria-label',`View volume ${number} cover PDF`);cover.target='_blank';cover.rel='noopener noreferrer';
   }
  }
 }
 if(view.checkoutAvailable){const orderSection=el('section');orderSection.className='order-callout';el('h2','Order a printed copy',orderSection);el('p','Choose your volumes and print options. Quotes in USD, but payment available in 135+ currencies. Ships worldwide, with local printing in Australia, Canada, France, India, UK, and US.',orderSection);link('Choose print options','checkout.html?id='+encodeURIComponent(id),orderSection).className='button-link'}
 if(job.omittedFiles?.length){const details=el('details');el('summary',`${job.omittedFiles.length} omitted files`,details);for(const file of job.omittedFiles)el('p',file,details)}
 if(view.showAdminLink)link('Manage this snapshot','/admin/licenses/'+encodeURIComponent(job.id),el('p'));
 if(job.status==='queued'||job.status==='running')setTimeout(()=>snapshot().catch(error=>el('p',error.message)),3000);
}
async function order() {
 const id = params.get('id');
 const token = new URLSearchParams(location.hash.slice(1)).get('token');
 if (!id || !token) throw new Error('Open the private order link from checkout.');
 const load = () => json('/v1/orders/'+encodeURIComponent(id), {headers:{Authorization:'Bearer '+token}});
 const data = await load();
 const snapshotURL = 'snapshot.html?id='+encodeURIComponent(data.snapshot);
 const supportURL = 'contact.html?'+new URLSearchParams({order:id});
 const messages = {
  'Waiting for payment': 'We’re waiting for payment confirmation. Reload this page to check for updates.',
  'Payment received': 'We’ve received your payment.',
  'Queued for fulfillment': 'We’ve received your payment and are preparing your order for printing.',
  'Submitting to Lulu': 'We’re sending your order to Lulu Press, our printing partner.',
  'Submitted to Lulu': 'We’ve received your payment and sent your order to Lulu Pressfor printing.',
  'In production': 'Lulu is printing your order.',
  'Production delayed': 'Lulu Press has reported a delay in production.',
  'Shipped': 'Lulu Press has shipped your order.',
  'Payment received · fulfillment needs review': 'We’ve received your payment. Your order needs review before it can proceed.'
 };
 const header = el('header');
 header.className = 'order-header';
 const status = el('div',undefined,header);
 status.setAttribute('role','status');
 const heading = el('h1',undefined,status);
 const message = el('p',undefined,status);
 const reference = el('p',undefined,header);
 reference.className = 'order-reference';
 if (data.createdAt) {
  const date = new Date(data.createdAt);
  if (!Number.isNaN(date.getTime())) reference.append(date.toLocaleDateString(undefined,{dateStyle:'long'}));
 }
 el('span','Order '+data.id,reference);

 const tracking = el('section');
 tracking.className = 'order-tracking';
 tracking.hidden = true;
 const details = el('div');
 details.className = 'order-details';
 const book = el('section',undefined,details);
 const title = el('h2',data.repository,book);
 const volumes = data.volumes?.length ? data.volumes : [1];
 const copies = data.copies || 1;
 const selection = volumes.length === 1 ? 'Volume '+volumes[0] : 'Volumes '+volumes.join(', ');
 el('p',selection+' · '+copies+(copies===1?' copy':' copies')+(volumes.length>1?' each':''),book);
 if (data.printOption) el('p',data.printOption,book);
 link('View book and PDFs',snapshotURL,book);
 const receipt = el('section',undefined,details);
 receipt.className = 'order-receipt';
 el('h2','Order summary',receipt);
 const totals = el('dl',undefined,receipt);
 totals.className = 'quote-totals';
 const help = el('div');
 help.className = 'order-help';
 el('p','Keep this private link to check your order status.',help);
 link('Contact support',supportURL,help);

 function update(current) {
  if (heading.textContent !== current.status) {
   heading.textContent = current.status;
   message.textContent = messages[current.status] || '';
   header.classList.toggle('needs-review',current.status.includes('review') || current.status==='Production delayed');
  }
  const shipments = current.shipments || [];
  tracking.hidden = !shipments.length;
  if (shipments.length && !tracking.childElementCount) {
   el('h2','Shipment tracking',tracking);
   for (const shipment of shipments) {
    const row = el('div',undefined,tracking);
    const label = [shipment.carrier, shipment.trackingNumber].filter(Boolean).join(' · ');
    if (label) el('span',label,row);
    shipment.trackingUrls?.forEach((url,index)=>{
     if (!url.startsWith('https://')) return;
     const track = link('Track shipment'+(shipment.trackingUrls.length>1?' '+(index+1):''),url,row);
     track.target = '_blank';
     track.rel = 'noopener noreferrer';
     if (label) track.setAttribute('aria-label',track.textContent+' — '+label);
    });
   }
  }
  const amounts = [
   ['Paid', current.localPayment],
   ['Subtotal', current.subtotal],
   [current.shippingName ? 'Shipping · '+current.shippingName : 'Shipping', current.shipping],
   ['Tax', current.tax], [current.localPayment ? 'Total (USD)' : 'Total', current.total]
  ].filter(([,amount])=>amount);
  const values = amounts.flat();
  if (values.length !== totals.children.length || values.some((value,i)=>value!==totals.children[i].textContent)) {
   totals.replaceChildren();
   totals.classList.toggle('local-payment',Boolean(current.localPayment));
   for (const [label,amount] of amounts) {
    el('dt',label,totals);
    el('dd',amount,totals);
   }
  }
 }
 update(data);
 // The public preview is optional. Never send the order token with this request.
 json('/v1/snapshots/'+encodeURIComponent(data.snapshot)+'/view').then(view=>{
  if (view.job?.bookTitle) title.textContent = view.job.bookTitle;
  if (volumes.includes(1)) showFrontCover(book,view.coverPreview,snapshotURL);
 }).catch(()=>{});
}
const page=document.body.dataset.page;(page==='checkout'?checkoutPage:({repository,snapshot,order}[page]||(()=>Promise.reject(new Error('Unknown page')))))().catch(error=>{if(page==='snapshot')trackSnapshotPageview('');
 if(page==='repository')trackPageview('',new URLSearchParams());
 el('p',error.message)});
