export const fr = {
  'language.fr': 'Français',
  'language.ar': 'العربية',

  'banner.offline.title': 'Mode hors ligne',
  'banner.offline.body': 'Le travail local continue sur ce poste. Les envois partiront au retour du réseau.',
  'banner.department.title': '{name} injoignable',
  'banner.department.body': 'Le travail local continue. Les demandes attendront son retour.',
  'banner.departments.title': '{count} services injoignables',
  'banner.nosave.title': 'Enregistrement impossible sur ce poste',
  'banner.nosave.body': 'Notez sur papier. Vous saisirez au retour du serveur.',
  'banner.back.title': 'Réseau rétabli',
  'banner.back.body': 'Les envois en attente partent maintenant.',
  'banner.back.action': 'Compris',
  'banner.since': 'depuis {time}',
  'banner.at': 'à {time}',
  'banner.signin.body': "La connexion fonctionne sans réseau : votre compte est sur le serveur de l'hôpital.",

  'signin.place': 'Ce poste',
  'signin.place.body':
    "Les fiches de ce poste restent sur le serveur de l'hôpital. Après 10 minutes sans activité l'écran se verrouille ; ce qui est saisi n'est pas perdu.",
  'signin.title': 'Se connecter',
  'signin.id': 'Identifiant',
  'signin.password': 'Mot de passe',
  'signin.submit': 'Se connecter',
  'signin.role': 'Votre rôle et votre service viennent de votre compte.',
  'signin.forgot': "Mot de passe oublié : l'administrateur de l'hôpital le réinitialise, poste 1200.",

  'lock.title': 'Écran verrouillé',
  'lock.body': "Rien n'est perdu. Saisissez votre mot de passe pour reprendre.",
  'lock.unlock': 'Déverrouiller',
  'lock.switch': 'Changer de personne (efface la saisie)',

  'error.wrong': 'Identifiant ou mot de passe incorrect.',
  'error.wait': "Trop d'essais. Attendez 5 minutes.",
  'error.no_access': 'Votre fonction ne le permet pas.',
  'error.offline': 'Le serveur de ce poste ne répond pas.',
  'error.unknown': 'Une erreur est survenue. Réessayez.',

  'mock.tag': 'Données simulées',

  'department.admission': 'Admission',
  'department.maternity': 'Maternité',
  'department.laboratory': 'Laboratoire',
  'department.pharmacy': 'Pharmacie',
  'department.radiology': 'Radiologie',
  'department.surgery': 'Chirurgie',
  'department.gateway': 'Réseau',

  'role.nurse': 'infirmier',
  'role.nurse.maternity': 'sage-femme',
  'role.doctor': 'médecin',
  'role.admission_clerk': "agent d'admission",
  'role.lab_technician': 'technicien de laboratoire',
  'role.lab_doctor': 'médecin biologiste',
  'role.pharmacist': 'pharmacien',
  'role.radiology_staff': 'manipulateur radio',
  'role.guard_director': 'directeur de garde',
  'role.administrator': 'administrateur',
} as const

export type TextKey = keyof typeof fr
