// Help (TASK-005): remembers closed "How to use this page" boxes and shows
// ⓘ hints in a floating box on mouse-over, keyboard focus or tap.
(function () {
  document.querySelectorAll('details[data-howto]').forEach(function (d) {
    var key = 'howto-closed-' + d.dataset.howto;
    try { if (localStorage.getItem(key) === '1') d.open = false; } catch (e) {}
    d.addEventListener('toggle', function () {
      try { localStorage.setItem(key, d.open ? '0' : '1'); } catch (e) {}
    });
  });

  var tip = document.createElement('div');
  tip.className = 'hint-box';
  tip.setAttribute('role', 'tooltip');
  tip.hidden = true;
  document.body.appendChild(tip);
  var current = null;

  function show(el) {
    current = el;
    tip.textContent = el.dataset.hint;
    tip.hidden = false;
    var r = el.getBoundingClientRect(), w = tip.offsetWidth, h = tip.offsetHeight;
    var left = Math.min(Math.max(8, r.left + r.width / 2 - w / 2), window.innerWidth - w - 8);
    var top = r.top - h - 8;
    if (top < 8) top = r.bottom + 8; // no room above: show below
    tip.style.left = left + 'px';
    tip.style.top = top + 'px';
  }
  function hide() { current = null; tip.hidden = true; }

  document.addEventListener('mouseover', function (e) {
    var el = e.target.closest && e.target.closest('.hint');
    if (el) show(el); else if (current && document.activeElement !== current) hide();
  });
  document.addEventListener('focusin', function (e) {
    if (e.target.classList && e.target.classList.contains('hint')) show(e.target);
  });
  document.addEventListener('focusout', function (e) {
    if (e.target === current) hide();
  });
  // A hint inside a label must not open or toggle the label's control.
  document.addEventListener('click', function (e) {
    var el = e.target.closest && e.target.closest('.hint');
    if (!el) return;
    e.preventDefault();
    el.focus();
    show(el); // tap elsewhere, Escape or scrolling closes it
  });
  document.addEventListener('keydown', function (e) { if (e.key === 'Escape') hide(); });
  window.addEventListener('scroll', hide, true);
})();
