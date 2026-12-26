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
const coverPalette = {
 forest: ['Forest green', '#103c33'], burgundy: ['Burgundy', '#521f2b'],
 midnight: ['Midnight blue', '#14263f'], charcoal: ['Charcoal', '#252525'],
 teal: ['Dark teal', '#192e36'], aubergine: ['Aubergine', '#38263c'],
 espresso: ['Espresso', '#392a23'], olive: ['Deep olive', '#343c24']
};

function coverSVG(key) {
 return `<svg viewBox="0 0 612 792" aria-hidden="true" fill="#dabe79" text-anchor="middle">
     <defs><g id="${key}-corner">
      <path d="M271 0H48V17H17V48H0V361 M271 5H53V22H22V53H5V361 M30 48V30H48" stroke="#dabe79" stroke-width="2" fill="none"/>
      <path d="M7 1l6 6-6 6-6-6z M39 36l3 3-3 3-3-3z"/>
     </g></defs>
     <use href="#${key}-corner" transform="translate(35 35)"/>
     <use href="#${key}-corner" transform="translate(577 35) scale(-1 1)"/>
     <use href="#${key}-corner" transform="translate(35 757) scale(1 -1)"/>
     <use href="#${key}-corner" transform="translate(577 757) scale(-1 -1)"/>
     <text x="306" y="99" font-size="17" letter-spacing="4">SOURCE BOUND</text>
     <g class="cover-sample" transform="translate(306 291)" stroke="#dabe79" fill="none"></g>
     <path class="cover-ornament" transform="translate(306 291)" stroke="#dabe79" stroke-width="1.2" fill="none"/>
     <text class="cover-owner" x="306" y="493" font-size="22"></text>
     <text class="cover-title" x="306" y="566" fill="#f9edd2"></text>
     <text class="cover-volume" x="306" y="625" font-size="21" fill="#f9edd2"></text>
     <text class="cover-date" x="306" y="703" font-size="16"></text>
    </svg>`;
}

function setCoverTitle(svg, owner, name) {
 const canvas = document.createElement('canvas').getContext('2d');
 function fit(node, text, size) {
  canvas.font = size + 'px "Times New Roman", serif';
  node.textContent = text;
  node.setAttribute('font-size', Math.min(size, size * 480 / Math.max(canvas.measureText(text).width, 1)));
 }
 fit(svg.querySelector('.cover-owner'), owner + '  /', 22);
 const title = svg.querySelector('.cover-title');
 canvas.font = '32px "Times New Roman", serif';
 if (canvas.measureText(name).width > 480) {
  const letters = Array.from(name);
  const half = Math.floor(letters.length / 2);
  title.setAttribute('y', '539');
  fit(title, letters.slice(0, half).join(''), 36);
  const rest = title.cloneNode();
  rest.setAttribute('y', '580');
  fit(rest, letters.slice(half).join(''), 36);
  title.after(rest);
 } else {
  fit(title, name, 72);
 }
}

function showFrontCover(section, preview, href, openPDF = false) {
 if (!preview?.ornamentPath || !Object.hasOwn(coverPalette, preview.color)) return;
 const text = document.createElement('div');
 text.append(...section.childNodes);
 section.classList.add('with-front-cover');
 const cover = link('', href, section);
 cover.className = 'front-cover';
 const volume = preview.volumes > 1 ? 'volume 1 ' : '';
 cover.setAttribute('aria-label', openPDF ? 'View ' + volume + 'cover PDF in a new tab' : 'View ' + preview.name + ' snapshot');
 if (openPDF) {
  cover.target = '_blank';
  cover.rel = 'noopener noreferrer';
 }
 cover.innerHTML = coverSVG('saved');
 const svg = cover.querySelector('svg');
 svg.style.background = coverPalette[preview.color][1];
 setCoverTitle(svg, preview.owner, preview.name);
 svg.querySelector('.cover-sample').remove();
 svg.querySelector('.cover-ornament').setAttribute('d', preview.ornamentPath);
 svg.querySelector('.cover-date').textContent = (preview.date || '').toUpperCase();
 if (preview.volumes > 1) svg.querySelector('.cover-volume').textContent = 'Volume I';
 section.append(text);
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
 const selected = Object.hasOwn(coverPalette, history.DefaultCoverColor) ? history.DefaultCoverColor : 'forest';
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
 const url = new URL(history.RepositoryURL);
 const owner = archive ? url.host : history.Repository.split('/')[0];
 const name = archive ? url.pathname.split('/').pop() : history.Repository.slice(owner.length + 1);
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

function editionName(run) {
 const edition = run.Edition === 'full' ? 'Full Repository' : 'Source Edition';
 const color = coverPalette[run.CoverColor];
 return color ? edition + ' · ' + color[0] : edition;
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
  const edition=editionName(featured);
  el('h3',edition,card);
  const linkPrint=link('View this book and print options',featured.URL.replace(/^\//,''),card);linkPrint.className='button-link';
  const date=new Date(featured.Timestamp);if(!Number.isNaN(date.getTime()))el('p',`Created ${new Intl.DateTimeFormat(undefined,{year:'numeric',month:'short',day:'numeric'}).format(date)}${featured.Volumes?` · ${featured.Volumes} ${featured.Volumes===1?'volume':'volumes'}`:''}`,card);
  showFrontCover(card, featured.CoverPreview, linkPrint.href);
  const others=history.Prints.filter(run=>run!==featured);
  if(others.length){const details=el('details');details.className='other-print-runs';el('summary','See other print runs',details);const list=el('ul',undefined,details);list.className='print-history';for(const run of others){const item=el('li',undefined,list);const runEdition=editionName(run);const status=run.LicenseReviewRequired?'Awaiting license review':(run.Status||'').replace(/^./,c=>c.toUpperCase());const a=link(`${runEdition} · ${status} · ${run.Date}`,run.URL.replace(/^\//,''),item);}}
 }else if(history.Prints?.length){
  const readyReview=history.Prints.some(run=>run.Status==='ready'&&run.LicenseReviewRequired);
  const running=history.Prints.some(run=>run.Status==='queued'||run.Status==='running');
  const failed=history.Prints.length>0&&history.Prints.every(run=>run.Status==='failed');
  el('p',readyReview?'Print editions are awaiting license review. They’ll appear here as available books once approved.':running?'Print editions are currently generating. Check back here when they’re ready.':failed?'All previous print runs failed to generate. You can try creating a new edition below.':'No approved print editions are available yet. Check a previous run’s status below.');
  const details=el('details');el('summary','See print run status',details);const list=el('ul',undefined,details);list.className='print-history';for(const run of history.Prints){const item=el('li',undefined,list);const runEdition=editionName(run);const status=run.LicenseReviewRequired?'Awaiting license review':(run.Status||'').replace(/^./,c=>c.toUpperCase());link(`${runEdition} · ${status} · ${run.Date}`,run.URL.replace(/^\//,''),item);}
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
  <fieldset class="cover-picker">
   <legend>Cover color</legend>
   <div class="cover-layout">
    ${coverSVG('picker')}
    <div><div class="cover-choices"></div><small>Sample ornament. The same color applies to every volume.</small></div>
   </div>
  </fieldset>
  <p data-current-commit>Loading the version to capture…</p>
  <p class="license-note">Some projects need a license review before PDFs can be downloaded or printed. We’ll show the review status after generation.</p>
  <button>Create print-ready PDFs</button><p role="status" aria-live="polite"></p>`;
 form.querySelector('[name=edition]').addEventListener('change',event=>{form.querySelector('#source-overrides').hidden=event.target.value==='full'});
 const updatePreview = coverPicker(form, history, archive);
 const status=form.querySelector('[role=status]');let head;
 const lookup=()=>json('/v1/repositories/lookup?'+new URLSearchParams({url}));const current=form.querySelector('[data-current-commit]');
 if (archive) current.textContent = 'Version to capture: the ZIP archive you provided (its checksum will be recorded).';
 else lookup().then(data=>{head=data.currentSha;updatePreview(data);current.textContent=`Version to capture: current commit on ${data.branch} `;commitBadge(data.currentSha,current);const explain=el('small','. This identifies the exact version included in the book.',current)}).catch(error=>current.textContent=error.message);
 form.addEventListener('submit',async event=>{event.preventDefault();const button=form.querySelector('button');button.disabled=true;status.textContent='Queuing snapshot…';try{const values=new FormData(form);const submission={repositoryUrl:url,coverColor:values.get('coverColor'),edition:values.get('edition'),expectedSha:archive?undefined:head||(await lookup()).currentSha};if(submission.edition==='source'){submission.includePaths=values.get('include').split(/\r?\n/).map(s=>s.trim()).filter(Boolean);submission.excludePaths=values.get('exclude').split(/\r?\n/).map(s=>s.trim()).filter(Boolean)}const job=await json('/v1/repositories',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(submission)});location.href='snapshot.html?id='+encodeURIComponent(job.id)}catch(error){head=undefined;status.textContent=error.message}finally{button.disabled=false}});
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
 if(coverPalette[job.coverColor])el('p',coverPalette[job.coverColor][0]+' Library cover',editionInfo);
 if (hasDownloads) showFrontCover(editionInfo, job.coverPreview, `${API}/repositories/${encodeURIComponent(id)}/print-files/1/cover.pdf`, true);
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
