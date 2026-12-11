'use strict';

const signIn = document.getElementById('sign-in');
const signedIn = document.getElementById('signed-in');
const staff = document.getElementById('staff');

function show(person) {
  session.start(person.id);
  signIn.hidden = true;
  signedIn.hidden = false;
  document.getElementById('name').textContent = person.name;
  document.getElementById('roles').textContent = person.roles.map((r) => `${r.role} (${r.department})`).join(', ');
  staff.hidden = !person.roles.some((r) => r.role === 'administrator');
}

signIn.addEventListener('submit', async (event) => {
  event.preventDefault();
  const alert = signIn.querySelector('[role=alert]');
  alert.textContent = '';
  try {
    show(await session.call('POST', '/api/session', { id: signIn.elements.id.value, password: signIn.password.value }));
  } catch (error) {
    alert.textContent = session.text(error);
  }
  signIn.password.value = '';
});

document.getElementById('sign-out').addEventListener('click', async () => {
  session.stop();
  await session.call('DELETE', '/api/session').catch(() => {});
  location.replace('/');
});

staff.addEventListener('submit', async (event) => {
  event.preventDefault();
  const alert = staff.querySelector('[role=alert]');
  const [role, department] = staff.elements.role.value.split(':');
  try {
    await session.call('POST', '/api/staff', {
      id: staff.elements.id.value, name: staff.elements.name.value, password: staff.password.value, roles: [{ role, department }],
    });
    alert.textContent = 'Compte créé · تم إنشاء الحساب';
    staff.reset();
  } catch (error) {
    alert.textContent = session.text(error);
  }
});

session.call('GET', '/api/session').then(show, () => {});
