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
 svg.querySelectorAll('.cover-title').forEach(node=>{if(node!==title)node.remove()});
 title.setAttribute('y','566');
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

let coverSequence = 0;
function showFrontCover(section, preview, href, openPDF = false) {
 if (!preview?.ornamentPath || !Object.hasOwn(coverPalette, preview.color)) return;
 const text = document.createElement('div');
 text.append(...section.childNodes);
 section.classList.add('with-front-cover');
 const cover = document.createElement('a');
 cover.href = href;
 section.append(cover);
 cover.className = 'front-cover';
 const volume = preview.volumes > 1 ? 'volume 1 ' : '';
 cover.setAttribute('aria-label', openPDF ? 'View ' + volume + 'cover PDF in a new tab' : 'View ' + preview.name + ' snapshot');
 if (openPDF) {
  cover.target = '_blank';
  cover.rel = 'noopener noreferrer';
 }
 cover.innerHTML = coverSVG('saved-' + ++coverSequence);
 const svg = cover.querySelector('svg');
 svg.style.background = coverPalette[preview.color][1];
 setCoverTitle(svg, preview.owner, preview.name);
 svg.querySelector('.cover-sample').remove();
 svg.querySelector('.cover-ornament').setAttribute('d', preview.ornamentPath);
 svg.querySelector('.cover-date').textContent = (preview.date || '').toUpperCase();
 if (preview.volumes > 1) svg.querySelector('.cover-volume').textContent = 'Volume I';
 section.append(text);
}
