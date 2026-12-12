// Every word of the story, in French and Arabic. The Arabic is a draft for
// the team to check, as on the screens. What the scenes say comes from the
// code and spec.md (§5): nothing here describes a behaviour we do not have.
// Times such as 14:05 are illustrative, from the Figma story of 11 December.

export type Language = 'fr' | 'ar'

export interface SceneText {
  kicker: string
  title: string
  body: string[]
  fact: string // "what really happens", in one or two sentences
}

interface Text {
  ui: Record<
    | 'simulation'
    | 'invented'
    | 'switch'
    | 'switchLang'
    | 'hospitalA'
    | 'hospitalNetwork'
    | 'internet'
    | 'gateway'
    | 'maternity'
    | 'pharmacy'
    | 'laboratory'
    | 'hospitalB'
    | 'hospitalC'
    | 'cut'
    | 'down'
    | 'agreement'
    | 'agreed'
    | 'waiting'
    | 'local'
    | 'outbox'
    | 'outboxEmpty'
    | 'retry'
    | 'lost'
    | 'duplicates'
    | 'fact'
    | 'scrollHint'
    | 'bannerPharmacy'
    | 'bannerHospitals'
    | 'bannerBack'
    | 'tagRequested'
    | 'tagDelivered'
    | 'tagResult'
    | 'tagNotReceived'
    | 'tagCatchUp'
    | 'tagStored'
    | 'tagAlone'
    | 'tagCourier'
    | 'tagPaper'
    | 'legendLan'
    | 'legendInternet'
    | 'legendMessage',
    string
  >
  scenes: SceneText[]
}

const fr: Text = {
  ui: {
    simulation: 'Simulation',
    invented: 'Données inventées. Aucun vrai patient.',
    switch: 'العربية',
    switchLang: 'ar',
    hospitalA: 'Hôpital A',
    hospitalNetwork: "Réseau de l'hôpital, sans internet",
    internet: 'Internet · tunnel chiffré',
    gateway: 'Passerelle',
    maternity: 'Maternité',
    pharmacy: 'Pharmacie',
    laboratory: 'Laboratoire',
    hospitalB: 'Hôpital B',
    hospitalC: 'Hôpital C',
    cut: 'coupé',
    down: 'arrêtée',
    agreement: 'Accord entre hôpitaux',
    agreed: 'Accordé · 2 sur 3',
    waiting: "En attente d'accord",
    local: 'Dans cet hôpital seulement',
    outbox: "Boîte d'envoi de A",
    outboxEmpty: 'vide',
    retry: 'nouvel essai : 1 s, 2 s, 4 s… puis toutes les 30 s',
    lost: 'Perdus',
    duplicates: 'Doublons',
    fact: 'Ce qui se passe vraiment',
    scrollHint: 'Faites défiler',
    bannerPharmacy: 'Pharmacie injoignable depuis 14:05',
    bannerHospitals: 'Autres hôpitaux injoignables depuis 14:05',
    bannerBack: 'Réseau rétabli',
    tagRequested: 'Demandée',
    tagDelivered: 'Délivrée',
    tagResult: 'Résultat libéré',
    tagNotReceived: 'Non reçue · appelez',
    tagCatchUp: 'Après 41 ? → 42, 43',
    tagStored: 'Enregistrée',
    tagAlone: 'Seul : attend',
    tagCourier: 'Clé USB scellée',
    tagPaper: 'Fiche n°03 + QR',
    legendLan: "réseau de l'hôpital",
    legendInternet: 'internet',
    legendMessage: 'message',
  },
  scenes: [
    {
      kicker: 'Wasl · simulation',
      title: 'Le dossier arrive. Avec ou sans réseau.',
      body: [
        "Trois hôpitaux. Dans l'hôpital A, la maternité, la pharmacie et le laboratoire ont chacun leur propre machine.",
        "Faites défiler : d'abord une journée normale, puis on coupe un service, puis internet. Regardez ce qui continue, ce qui attend, et comment tout revient.",
      ],
      fact: "Une simulation pour expliquer. Le vrai système tourne dans des conteneurs (make up) et se casse pour de vrai avec le simulateur.",
    },
    {
      kicker: "01 · Dans l'hôpital A",
      title: 'Chaque service a sa machine et sa base de données.',
      body: [
        "La maternité, la pharmacie et le laboratoire ne dépendent pas d'un serveur central. Chacun garde ses données et connecte son personnel sur place.",
        "Ils se parlent sur le réseau de l'hôpital. Internet n'est pas nécessaire pour travailler ensemble.",
      ],
      fact: "Une base de données par service. Entre services : le réseau de l'hôpital, chiffré, avec un certificat par machine (TLS mutuel, port 8443).",
    },
    {
      kicker: '02 · Une journée normale',
      title: 'La maternité demande, les services répondent.',
      body: [
        "Amina saigne après l'accouchement. La maternité demande de l'acide tranexamique à la pharmacie et une NFS au laboratoire.",
        'La pharmacie délivre, le laboratoire libère le résultat. La maternité voit chaque étape.',
      ],
      fact: 'Chaque chose a un seul propriétaire : seule la pharmacie touche à son stock, seul le laboratoire libère un résultat. Les autres envoient une demande.',
    },
    {
      kicker: '03 · Entre hôpitaux, par internet',
      title: 'Une entrée partagée est accordée à 2 sur 3.',
      body: [
        "L'hôpital A partage le résultat dans le dossier partagé d'Amina. Seule la passerelle de A parle aux autres hôpitaux.",
        "B et C l'enregistrent. Dès que deux hôpitaux sur trois l'ont, l'entrée est « Accordée » : plus personne ne peut la réécrire.",
      ],
      fact: "Un tunnel chiffré entre hôpitaux (Nebula). Chaque entrée est chiffrée pour chaque hôpital qui la reçoit, et signée par l'hôpital qui l'écrit. L'accord suit Raft : trois votants, un journal.",
    },
    {
      kicker: '04 · La pharmacie tombe',
      title: 'La maternité continue. Sa demande attend.',
      body: [
        "14:05, la machine de la pharmacie s'arrête. La maternité ne s'arrête pas : un bandeau dit que la pharmacie est injoignable.",
        "La nouvelle demande reste sur la machine de la maternité. Urgente et non reçue après une minute, l'écran dit d'appeler. Le laboratoire, lui, n'est pas touché.",
      ],
      fact: "Rien ne s'affiche comme reçu avant que ce soit vrai. « Non reçue · appelez » apparaît après 1 minute pour une demande urgente, avec le numéro du poste.",
    },
    {
      kicker: '05 · La pharmacie revient',
      title: 'Elle rattrape seule, sans rien répéter.',
      body: [
        "14:21, la pharmacie redémarre. Elle demande à la maternité : « qu'est-ce qui vient après le numéro 41 ? »",
        'Elle reçoit 42 et 43, dans l\'ordre. La demande passe à « Reçue ». Personne ne ressaisit rien.',
      ],
      fact: 'Chaque service numérote ce qu\'il écrit. Un élément reçu deux fois ne change rien : il a le même identifiant.',
    },
    {
      kicker: '06 · Internet coupé',
      title: "L'hôpital A travaille seul. Ses envois attendent.",
      body: [
        "Le lien vers B et C tombe. Dans l'hôpital A, rien ne change : la maternité, la pharmacie et le laboratoire continuent sur leur réseau.",
        "Les messages pour les autres hôpitaux s'accumulent dans la boîte d'envoi de A. L'entrée partagée reste « En attente d'accord ». B et C, eux, sont deux : ils continuent de s'accorder.",
      ],
      fact: "Chaque passerelle demande aux autres toutes les 10 s si elles répondent. Un message en attente repart après 1, 2, 4 secondes, puis toutes les 30 s au plus.",
    },
    {
      kicker: '07 · Internet revient',
      title: 'Chaque message arrive une fois, dans l\'ordre.',
      body: [
        "La boîte d'envoi se vide. B et C reçoivent chaque message une seule fois, et l'entrée d'Amina devient « Accordée ».",
        "Rien n'est perdu, rien n'est en double.",
      ],
      fact: "Celui qui reçoit range chaque message par expéditeur et par numéro, et reconnaît l'expéditeur à sa clé, jamais à ce que dit le message.",
    },
    {
      kicker: '08 · Coupure longue',
      title: 'Une clé USB, ou une feuille de papier.',
      body: [
        "Si internet ne revient pas, les messages en attente sont copiés dans un paquet scellé. Quelqu'un le porte à l'hôpital B sur une clé USB, qui ne peut ni le lire ni le modifier. B renvoie un reçu signé.",
        "Pour un transfert, la fiche d'évacuation s'imprime avec un code QR. B la lit sans réseau : c'est la même entrée signée que le réseau aurait portée.",
      ],
      fact: 'Le paquet est refait toutes les 30 s et expire après 7 jours. À l\'arrivée : taille, signature, date, rejeu, puis une personne accepte.',
    },
    {
      kicker: 'À retenir',
      title: "Le travail local n'attend jamais un autre hôpital.",
      body: [
        "Chaque service travaille seul. Chaque hôpital travaille seul. Ce qui doit être partagé attend, puis arrive une fois.",
        'Le simulateur du projet casse le vrai système de la même façon, devant vous.',
      ],
      fact: 'Perdus : 0. Doublons : 0. Rien ne s\'affiche comme accordé avant de l\'être.',
    },
  ],
}

const ar: Text = {
  ui: {
    simulation: 'محاكاة',
    invented: 'بيانات مختلقة. لا يوجد أي مريض حقيقي.',
    switch: 'Français',
    switchLang: 'fr',
    hospitalA: 'المستشفى A',
    hospitalNetwork: 'شبكة المستشفى، بدون إنترنت',
    internet: 'الإنترنت · نفق مشفّر',
    gateway: 'البوابة',
    maternity: 'الولادة',
    pharmacy: 'الصيدلية',
    laboratory: 'المخبر',
    hospitalB: 'المستشفى B',
    hospitalC: 'المستشفى C',
    cut: 'مقطوع',
    down: 'متوقفة',
    agreement: 'الاتفاق بين المستشفيات',
    agreed: 'متفق عليه · 2 من 3',
    waiting: 'في انتظار الاتفاق',
    local: 'في هذا المستشفى فقط',
    outbox: 'صندوق الإرسال في A',
    outboxEmpty: 'فارغ',
    retry: 'محاولة جديدة: 1 ث، 2 ث، 4 ث… ثم كل 30 ث',
    lost: 'ضائعة',
    duplicates: 'مكررة',
    fact: 'ما يحدث فعلًا',
    scrollHint: 'مرّر إلى الأسفل',
    bannerPharmacy: 'الصيدلية غير متاحة منذ 14:05',
    bannerHospitals: 'المستشفيات الأخرى غير متاحة منذ 14:05',
    bannerBack: 'عادت الشبكة',
    tagRequested: 'مطلوب',
    tagDelivered: 'صُرف',
    tagResult: 'صدرت النتيجة',
    tagNotReceived: 'لم يصل · اتصل',
    tagCatchUp: 'بعد 41؟ ← 42، 43',
    tagStored: 'محفوظ',
    tagAlone: 'وحده: ينتظر',
    tagCourier: 'مفتاح USB مختوم',
    tagPaper: 'البطاقة رقم 03 + QR',
    legendLan: 'شبكة المستشفى',
    legendInternet: 'الإنترنت',
    legendMessage: 'رسالة',
  },
  scenes: [
    {
      kicker: 'وصل · محاكاة',
      title: 'الملف يصل، بالشبكة أو بدونها.',
      body: [
        'ثلاثة مستشفيات. في المستشفى A، لكلٍّ من الولادة والصيدلية والمخبر جهازه الخاص.',
        'مرّر إلى الأسفل: يوم عادي أولًا، ثم نقطع مصلحة، ثم الإنترنت. لاحظ ما يستمر، وما ينتظر، وكيف يعود كل شيء.',
      ],
      fact: 'محاكاة للشرح. النظام الحقيقي يعمل في حاويات (make up) ويُقطع فعلًا بواسطة المحاكي.',
    },
    {
      kicker: '01 · داخل المستشفى A',
      title: 'لكل مصلحة جهازها وقاعدة بياناتها.',
      body: [
        'لا تعتمد الولادة والصيدلية والمخبر على خادم مركزي. كل واحدة تحفظ بياناتها وتُدخل موظفيها في مكانها.',
        'تتواصل عبر شبكة المستشفى. لا حاجة إلى الإنترنت للعمل معًا.',
      ],
      fact: 'قاعدة بيانات لكل مصلحة. بين المصالح: شبكة المستشفى، مشفّرة، بشهادة لكل جهاز (TLS متبادل، المنفذ 8443).',
    },
    {
      kicker: '02 · يوم عادي',
      title: 'الولادة تطلب، والمصالح تستجيب.',
      body: [
        'أمينة تنزف بعد الولادة. تطلب الولادة حمض الترانيكساميك من الصيدلية وتحليل NFS من المخبر.',
        'تصرف الصيدلية الدواء، ويُصدر المخبر النتيجة. ترى الولادة كل مرحلة.',
      ],
      fact: 'لكل شيء مالك واحد: الصيدلية وحدها تغيّر مخزونها، والمخبر وحده يُصدر النتيجة. الآخرون يرسلون طلبًا.',
    },
    {
      kicker: '03 · بين المستشفيات، عبر الإنترنت',
      title: 'يُتفق على المدخل المشترك عندما يحفظه 2 من 3.',
      body: [
        'يشارك المستشفى A النتيجة في الملف المشترك لأمينة. بوابة A وحدها تتحدث مع المستشفيات الأخرى.',
        'يحفظه B وC. بمجرد أن يحفظه مستشفيان من ثلاثة يصبح «متفقًا عليه»: لا أحد يستطيع إعادة كتابته.',
      ],
      fact: 'نفق مشفّر بين المستشفيات (Nebula). كل مدخل مشفّر لكل مستشفى يستلمه، وموقّع من المستشفى الذي كتبه. الاتفاق يتبع Raft: ثلاثة مصوّتين وسجل واحد.',
    },
    {
      kicker: '04 · تتوقف الصيدلية',
      title: 'تستمر الولادة. وطلبها ينتظر.',
      body: [
        'الساعة 14:05، يتوقف جهاز الصيدلية. لا تتوقف الولادة: شريط يقول إن الصيدلية غير متاحة.',
        'يبقى الطلب الجديد على جهاز الولادة. إذا كان عاجلًا ولم يصل بعد دقيقة، تقول الشاشة: اتصل. المخبر لم يتأثر.',
      ],
      fact: 'لا شيء يظهر كواصل قبل أن يصل فعلًا. «لم يصل · اتصل» تظهر بعد دقيقة للطلب العاجل، مع رقم الهاتف الداخلي.',
    },
    {
      kicker: '05 · تعود الصيدلية',
      title: 'تلحق وحدها، دون تكرار أي شيء.',
      body: [
        'الساعة 14:21، تعيد الصيدلية التشغيل. تسأل الولادة: «ما الذي جاء بعد الرقم 41؟»',
        'تستلم 42 و43، بالترتيب. يصبح الطلب «وصل». لا أحد يعيد إدخال أي شيء.',
      ],
      fact: 'كل مصلحة ترقّم ما تكتبه. العنصر الذي يصل مرتين لا يغيّر شيئًا: له نفس المعرّف.',
    },
    {
      kicker: '06 · انقطاع الإنترنت',
      title: 'يعمل المستشفى A وحده. ورسائله تنتظر.',
      body: [
        'ينقطع الاتصال بـB وC. داخل المستشفى A لا يتغير شيء: الولادة والصيدلية والمخبر تواصل العمل على شبكتها.',
        'تتراكم الرسائل الموجهة إلى المستشفيات الأخرى في صندوق إرسال A. يبقى المدخل المشترك «في انتظار الاتفاق». أما B وC فهما اثنان: يواصلان الاتفاق بينهما.',
      ],
      fact: 'كل بوابة تسأل الأخرى كل 10 ثوانٍ إن كانت تستجيب. الرسالة المنتظرة تُعاد بعد 1 ثم 2 ثم 4 ثوانٍ، ثم كل 30 ثانية على الأكثر.',
    },
    {
      kicker: '07 · يعود الإنترنت',
      title: 'تصل كل رسالة مرة واحدة، بالترتيب.',
      body: [
        'يفرغ صندوق الإرسال. يستلم B وC كل رسالة مرة واحدة، ويصبح مدخل أمينة «متفقًا عليه».',
        'لا شيء ضاع، ولا شيء مكرر.',
      ],
      fact: 'المستلم يرتب كل رسالة حسب المرسل والرقم، ويتعرف على المرسل من مفتاحه، لا مما تقوله الرسالة.',
    },
    {
      kicker: '08 · انقطاع طويل',
      title: 'مفتاح USB، أو ورقة.',
      body: [
        'إذا لم يعد الإنترنت، تُنسخ الرسائل المنتظرة في حزمة مختومة. يحملها شخص إلى المستشفى B على مفتاح USB لا يستطيع قراءتها ولا تغييرها. يعيد B وصلًا موقّعًا.',
        'عند التحويل، تُطبع بطاقة الإجلاء مع رمز QR. يقرؤها B بدون شبكة: إنه نفس المدخل الموقّع الذي كانت الشبكة ستنقله.',
      ],
      fact: 'تُعاد الحزمة كل 30 ثانية وتنتهي صلاحيتها بعد 7 أيام. عند الوصول: الحجم، التوقيع، التاريخ، الإعادة، ثم يقبلها شخص.',
    },
    {
      kicker: 'الخلاصة',
      title: 'العمل المحلي لا ينتظر أبدًا مستشفى آخر.',
      body: [
        'كل مصلحة تعمل وحدها. كل مستشفى يعمل وحده. ما يجب مشاركته ينتظر، ثم يصل مرة واحدة.',
        'محاكي المشروع يقطع النظام الحقيقي بنفس الطريقة، أمامكم.',
      ],
      fact: 'ضائعة: 0. مكررة: 0. لا شيء يظهر كمتفق عليه قبل أن يكون كذلك.',
    },
  ],
}

export const TEXT: Record<Language, Text> = { fr, ar }
