// Keeps a person signed in while they work, and locks the screen after 10 idle
// minutes. Locking never leaves the page, so nothing typed is lost. The server
// locks by itself too: this file only shows it.
'use strict';

const session = (() => {
  const IDLE = 10 * 60 * 1000;
  const PING = 30 * 1000;
  let id = null;
  let last = 0;
  let pinged = 0;
  let dialog = null;

  const messages = {
    wrong: 'Numéro ou mot de passe incorrect · الرقم أو كلمة المرور غير صحيحة',
    wait: 'Trop d\'essais. Attendez 5 minutes · محاولات كثيرة. انتظر 5 دقائق',
    no_access: 'Votre fonction ne le permet pas · وظيفتك لا تسمح بذلك',
    offline: 'La machine ne répond pas · الجهاز لا يستجيب',
  };

  // call returns the data, or throws an error with a code. When the session has
  // ended it locks the screen first.
  async function call(method, path, body) {
    let response, reply;
    try {
      response = await fetch(path, {
        method,
        headers: body ? { 'Content-Type': 'application/json' } : {},
        body: body && JSON.stringify(body),
      });
      reply = await response.json();
    } catch {
      throw Object.assign(new Error('offline'), { code: 'offline' });
    }
    if (reply.error) {
      if (['locked', 'signed_out'].includes(reply.error.code)) lock();
      throw Object.assign(new Error(reply.error.message), { code: reply.error.code });
    }
    return reply.data;
  }

  const text = (error) => messages[error.code] || error.message;

  function start(personID) {
    id = personID;
    last = pinged = Date.now();
  }

  function stop() { id = null; }

  function active() {
    if (!id || dialog) return;
    const now = Date.now();
    if (now - last >= IDLE) return lock(); // the machine was asleep
    last = now;
    if (now - pinged >= PING) {
      pinged = now;
      call('POST', '/api/session/active').catch(() => {});
    }
  }

  function lock() {
    if (!id || dialog) return;
    fetch('/api/session/lock', { method: 'POST' }).catch(() => {});
    document.body.classList.add('locked');
    dialog = document.createElement('dialog');
    dialog.id = 'lock';
    dialog.innerHTML = `<form>
      <h2>Écran verrouillé · <bdi lang="ar">الشاشة مقفلة</bdi></h2>
      <p>Rien n'est perdu. <bdi lang="ar">لم يُفقد أي شيء.</bdi></p>
      <p><strong></strong></p>
      <label>Mot de passe · <bdi lang="ar">كلمة المرور</bdi>
        <input name="password" type="password" autocomplete="current-password" required></label>
      <button>Déverrouiller · <bdi lang="ar">فتح</bdi></button>
      <button type="button">Changer de personne (efface la saisie) · <bdi lang="ar">تغيير المستخدم</bdi></button>
      <p role="alert"></p>
    </form>`;
    const form = dialog.querySelector('form');
    form.querySelector('strong').textContent = id;
    form.addEventListener('submit', async (event) => {
      event.preventDefault();
      const alert = form.querySelector('[role=alert]');
      alert.textContent = '';
      try {
        await call('POST', '/api/session', { id, password: form.password.value });
      } catch (error) {
        form.password.value = '';
        alert.textContent = text(error);
        return;
      }
      const open = dialog;
      dialog = null;
      open.remove();
      document.body.classList.remove('locked');
      start(id);
    });
    form.querySelector('button[type=button]').addEventListener('click', async () => {
      await fetch('/api/session', { method: 'DELETE' }).catch(() => {});
      location.replace('/');
    });
    dialog.addEventListener('cancel', (event) => event.preventDefault());
    const shown = dialog;
    dialog.addEventListener('close', () => { if (dialog === shown) shown.showModal(); });
    document.body.append(dialog);
    dialog.showModal();
  }

  for (const kind of ['keydown', 'input', 'pointerdown', 'pointermove', 'wheel']) {
    document.addEventListener(kind, active, { passive: true });
  }
  // The clock, not one long timer: a sleeping machine stops timers.
  setInterval(() => { if (id && Date.now() - last >= IDLE) lock(); }, 1000);

  return { call, text, start, stop };
})();
