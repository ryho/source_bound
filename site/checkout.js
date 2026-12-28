async function checkoutPage() {
 const id=params.get('id');if(!id)throw new Error('Choose a book before starting checkout.');
 const view=await json('/v1/snapshots/'+encodeURIComponent(id)+'/view');
 const {job}=view;
 const snapshotURL='snapshot.html?id='+encodeURIComponent(id);
 const volumes=view.printPageCounts?.length?view.printPageCounts.map((pages,i)=>({number:i+1,pages})):job.volumes||[];
 let title=job.bookTitle||view.repository;
 if(!job.bookTitle && /^https:\/\//i.test(view.repository)){
  const filename=new URL(view.repository).pathname.split('/').pop();
  try { title=decodeURIComponent(filename); } catch { title=filename; }
  title=title.replace(/\.zip$/i,'').replace(/[-_]+/g,' ');
 }
 const book=el('section');
 book.className='checkout-book';
 el('h1',title,book);
 const details=[editionTitle(job)];
 if(volumes.length){
  details.push(volumes.length===1?'1 volume':volumes.length+' volumes');
  const pages=volumes.reduce((sum,volume)=>sum+Number(volume.pages),0);
  if(pages>0) details.push(pages.toLocaleString()+' pages');
 }
 el('p',details.join(' · '),book);
 link('Back to the PDFs',snapshotURL,book);
 showFrontCover(book,view.coverPreview,snapshotURL);
 if(view.licenseReviewRequired){
  el('h2','License review needed before checkout');
  showLicenseReview(view);
  return;
 }
 if(!view.checkoutAvailable){el('p',job.licenseMessage||'This book is not available for checkout yet.');return}
 function orderWarning(parent) {
  const notice = el('p', undefined, parent);
  notice.className = 'order-warning';
  el('strong', 'Please don’t order a book yet.', notice);
  notice.append(' I haven’t tested the full printing and delivery process. This checkout accepts real payments.');
 }
 if(view.sandbox===false) orderWarning(app);
 const catalog=await json('/v1/print-options');
 if(view.sandbox!==false)el('p','Sandbox checkout — test payments and simulated printing only.').className='checkout-notice';
 const form=el('form');form.className='print-checkout';
 form.innerHTML=`
 <fieldset><legend>1. Choose your volumes</legend><div class="volume-shortcuts"><button type="button" data-pick="first" class="secondary">First volume</button><button type="button" data-pick="all" class="secondary">All volumes</button></div><div class="volume-choices"></div><label>Copies of each selected volume <input name="copies" type="number" min="1" max="10" value="1" required></label><p class="book-count"></p></fieldset>
 <fieldset><legend>2. Printing options</legend><p>Color Cover · Black &amp; White Interior · 8.5 × 11 inches · 60# White Paper</p><div class="checkout-fields">
 <label>Binding <select name="binding"><option value="standard">Paperback</option><option value="hardcover">Hardcover</option></select></label>
 <label>Cover finish <select name="finish"><option value="matte">Matte</option><option value="gloss">Gloss</option></select></label>
</div>
<div class="book-estimate" aria-live="polite"></div></fieldset>
 <fieldset id="delivery-address"><legend>3. Delivery address</legend><p>Lulu Press prints and ships your books. Orders in Australia, Canada, France, India, United Kingdom, and the United States are likely to print and ship locally, but not guaranteed. International orders may incur import duties.</p><div class="checkout-fields shipping-fields"></div>
 <label>Delivery service <select name="shipping_level" disabled><option value="">Enter your address to see services</option></select></label></fieldset>
 <button type="submit" hidden>Retry quote</button><p role="status" class="quote-status"></p>`;
 const choices=form.querySelector('.volume-choices');
 for(const volume of volumes){const card=el('label',undefined,choices);card.className='volume-choice';const input=el('input',undefined,card);input.type='checkbox';input.name='volume';input.value=volume.number;input.checked=params.get('selection')==='all'||volume.number===1;el('span',`Volume ${volume.number} · ${volume.pages} pages`,card)}
 const fields=form.querySelector('.shipping-fields');
 const country=el('select',undefined,el('label','Country or territory',fields));
 Object.assign(country,{name:'shipping_country',autocomplete:'country',required:true});
 const regions=new Intl.DisplayNames([document.documentElement.lang||'en'],{type:'region'});
 const countries=(catalog.shippingCountries||['US']).map(code=>[code,regions.of(code)]);
 countries.sort((a,b)=>a[1].localeCompare(b[1]));
 for(const [code,name] of countries) country.add(new Option(name,code));
 country.value='US';
 for(const [name,label,autocomplete,type,maxLength] of [['name','Full name','name','text',100],['phone','Phone number with country code','tel','tel',25],['line1','Street address','address-line1','text',150],['line2','Apartment or unit (optional)','address-line2','text',150],['city','City','address-level2','text',100],['state','State abbreviation','address-level1','text',100],['zip','ZIP code','postal-code','text',24]]){
  const field=el('label',label,form.querySelector('.shipping-fields')),input=el('input',undefined,field);Object.assign(input,{name:'shipping_'+name,type,autocomplete,maxLength,required:name!=='line2'});
 }
 function updateAddressFields(){
  const code=country.value, us=code==='US';
  const state=form.elements.shipping_state, zip=form.elements.shipping_zip;
  state.required=['US','CA','AU','BR','IN','MX','CN','JP'].includes(code);
  zip.required=state.required||code==='GB';
  state.parentElement.firstChild.textContent=us?'State abbreviation':'State, province or region'+(state.required?'':' (optional)');
  zip.parentElement.firstChild.textContent=us?'ZIP code':'Postal code'+(zip.required?'':' (if applicable)');
  state.maxLength=us?2:100;
  zip.maxLength=us?10:24;
  zip.inputMode=us?'numeric':'text';
  if(us){
   state.pattern='[A-Za-z]{2}';
   zip.pattern='[0-9]{5}(-[0-9]{4})?';
  }else{
   state.removeAttribute('pattern');
   zip.removeAttribute('pattern');
  }
 }
 updateAddressFields();
 const summary=el('section');summary.className='quote-summary';summary.hidden=true;
 const status=form.querySelector('.quote-status'),submit=form.querySelector('button[type=submit]');
 let quote, estimateSelection, estimateTimer, estimateRequest;
 const selectionKey=()=>[...choices.querySelectorAll('input:checked')].map(input=>input.value).join(',')+'|'+form.elements.copies.value+'|'+form.elements.binding.value+'|'+form.elements.finish.value;
 const estimate=form.querySelector('.book-estimate');
 function invalidate(){scheduleBookEstimate();quote=undefined;summary.hidden=true;const selected=[...form.querySelectorAll('[name=volume]:checked')].length,copies=Number(form.elements.copies.value)||1;form.querySelector('.book-count').textContent=`${selected} selected volume${selected===1?'':'s'} × ${copies} ${copies===1?'copy':'copies'} = ${selected*copies} ${selected*copies===1?'book':'books'}`;status.textContent=''}
 function resetShipping(){const service=form.elements.shipping_level;service.disabled=true;service.replaceChildren(new Option('Enter your address to see services',''))}
 let quoteSequence=0, quoteTimer;
 function scheduleQuote(resetRates){
  clearTimeout(quoteTimer);
  quoteSequence++;
  submit.hidden=true;
  if(resetRates)resetShipping();
  invalidate();
  if(form.checkValidity() && choices.querySelector('input:checked')){
   quoteTimer=setTimeout(()=>form.requestSubmit(),resetRates?650:0);
  }
 }
 function formChanged(event){
  if(event.target===country) updateAddressFields();
  scheduleQuote(event.target.name!=='shipping_level')}
 form.addEventListener('input',formChanged);
 form.addEventListener('change',event=>{
  if(event.target.matches('select, input[type=checkbox]'))formChanged(event);
 });
 for(const button of form.querySelectorAll('[data-pick]'))button.addEventListener('click',()=>{for(const input of choices.querySelectorAll('input'))input.checked=button.dataset.pick==='all'||input.value==='1';scheduleQuote(true)});
 const dollars=value=>new Intl.NumberFormat('en-US',{style:'currency',currency:'USD'}).format(Number(value)/100);
 function scheduleBookEstimate() {
  const selection = selectionKey();
  if (selection === estimateSelection) return;
  estimateSelection = selection;
  clearTimeout(estimateTimer);
  estimateRequest?.abort();

  const volumes = [...choices.querySelectorAll('input:checked')];
  if (!volumes.length) {
   estimate.textContent = 'Select at least one volume.';
   return;
  }
  if (!form.elements.copies.validity.valid) {
   estimate.textContent = 'Choose between 1 and 10 copies of each volume.';
   return;
  }
  const body = new URLSearchParams({
   selection: 'selected',
   copies: form.elements.copies.value,
   print_option: form.elements.binding.value + '-' + form.elements.finish.value
  });
  for (const volume of volumes) body.append('volume', volume.value);

  estimate.textContent = 'Checking book prices…';
  const request = new AbortController();
  estimateRequest = request;
  estimateTimer = setTimeout(async () => {
   try {
    const result = await json('/v1/snapshots/' + encodeURIComponent(id) + '/book-estimate', {
     method: 'POST',
     headers: {'Content-Type': 'application/x-www-form-urlencoded'},
     body,
     signal: request.signal
    });
    if (request.signal.aborted) return;
    estimate.replaceChildren();
    el('h3', 'Estimated book prices', estimate);
    for (const line of result.lines) {
     el('p', `Volume ${line.volume}: ${line.copies} × ${dollars(line.unitCents)} = ${dollars(line.totalCents)}`, estimate);
    }
    el('strong', `Books: ${dollars(result.booksCents)}`, estimate);
    el('p', 'Excludes delivery and sales tax. Quote in USD. Stripe Checkout also offers 135+ local currencies.', estimate);
   } catch (error) {
    if (!request.signal.aborted) estimate.textContent = error.message;
   }
  }, 300);
 }
 invalidate();
 form.addEventListener('submit',async event=>{
  event.preventDefault();clearTimeout(quoteTimer);submit.hidden=true;invalidate();if(!form.querySelector('[name=volume]:checked')){status.textContent='Select at least one volume.';return}
  const body=new URLSearchParams(new FormData(form));body.set('selection','selected');body.set('print_option',body.get('binding')+'-'+body.get('finish'));
  if(!catalog.options.some(option=>option.id===body.get('print_option'))){status.textContent='Choose an available print option.';return}
  // A response only applies to the exact form values used to request it.
  const sequence=++quoteSequence,requested=body.toString();status.textContent='Checking printing, delivery, and tax…';
  try{
   const result=await json('/v1/snapshots/'+encodeURIComponent(id)+'/quote',{method:'POST',headers:{'Content-Type':'application/x-www-form-urlencoded'},body});
   if(sequence!==quoteSequence)return;
   const current=new URLSearchParams(new FormData(form));current.set('selection','selected');current.set('print_option',current.get('binding')+'-'+current.get('finish'));
   if(current.toString()!==requested){status.textContent='Your options changed. Get an updated price.';return}
   const service=form.elements.shipping_level;
   if(!body.get('shipping_level')){
    const options=[...result.shippingOptions].sort((a,b)=>Number(a.costCents)-Number(b.costCents));
    if(!options.length){status.textContent='No shipping services are available for this address.';return}
    service.replaceChildren();
    for(const option of options){el('option',`${option.name} · ${dollars(option.costCents)}`,service).value=option.level}
    service.disabled=false;service.required=true;service.value=options[0].level;
    form.requestSubmit();return;
   }
   quote=result;summary.replaceChildren();el('h2','Your print quote',summary);el('p',result.printOption,summary);
   const list=el('ul',undefined,summary);for(const line of result.lines)el('li',`Volume ${line.volume}: ${line.copies} × ${dollars(line.unitCents)} = ${dollars(line.totalCents)}`,list);
   const totals=el('dl',undefined,summary);totals.className='quote-totals';for(const [label,value] of [['Books',result.booksCents],['Delivery',result.shippingCents],['Estimated tax',result.taxCents],['Estimated total',result.totalCents]]){el('dt',label,totals);el('dd',dollars(value),totals)}
   el('p','This quote includes books and shipping. Stripe confirms final sales tax cost before you pay. Quote is in USD. Stripe Checkout also offers 135+ local currencies.',summary);
   const checkout=el('form',undefined,summary);checkout.method='POST';checkout.action=API+'/repositories/'+encodeURIComponent(id)+'/checkout';const input=el('input',undefined,checkout);input.type='hidden';input.name='quote_id';input.value=result.quoteId;
   if(view.sandbox===false) orderWarning(checkout);
   el('button','Continue to secure checkout',checkout);checkout.addEventListener('submit',event=>{if(!quote||Date.now()>=Number(quote.expiresAt)*1000){event.preventDefault();scheduleQuote(false);status.textContent='Refreshing your expired quote…'}});
   summary.hidden=false;status.textContent='';
  }catch(error){if(sequence===quoteSequence){status.textContent=error.message;submit.hidden=false}}
 });
 scheduleQuote(true);
}
