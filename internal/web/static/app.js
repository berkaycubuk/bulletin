// Lightweight progressive enhancement: toggle star / read in place.
document.addEventListener('click', async (e) => {
  const star = e.target.closest('[data-star]');
  if (star) {
    e.preventDefault();
    const id = star.dataset.star;
    const res = await fetch(`/item/${id}/star`, { method: 'POST' });
    if (res.ok) star.classList.toggle('on');
    return;
  }

  const mark = e.target.closest('[data-read]');
  if (mark) {
    e.preventDefault();
    const id = mark.dataset.read;
    const res = await fetch(`/item/${id}/read`, { method: 'POST' });
    if (res.ok) {
      const row = mark.closest('[data-row]');
      if (row) row.classList.toggle('read');
      mark.textContent = mark.textContent.trim() === '✓' ? '○' : '✓';
    }
    return;
  }
});
