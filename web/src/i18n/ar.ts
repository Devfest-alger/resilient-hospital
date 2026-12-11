import type { TextKey } from './fr'

// Wording to be checked by an Arabic-speaking teammate before the demo (#37).
export const ar: Record<TextKey, string> = {
  'language.fr': 'Français',
  'language.ar': 'العربية',

  'banner.department.title': '{name} غير متاحة',
  'banner.departments.title': '{count} مصالح غير متاحة',
  'banner.department.body': 'يمكنك مواصلة العمل. ستنتظر الطلبات.',
  'banner.gateway.title': 'المشاركة والرموز المطبوعة غير متاحة',
  'banner.gateway.body': 'العمل المحلي مستمر في هذا المستشفى.',
  'banner.nosave.title': 'تعذّر الحفظ على هذا الجهاز',
  'banner.nosave.body': 'دوّن على الورق. ستُدخل البيانات عند عودة الخادم.',
  'banner.back.title': 'عادت الشبكة',
  'banner.back.body': 'تُرسل الآن العناصر المنتظرة.',
  'banner.back.action': 'فهمت',
  'banner.since': 'منذ {time}',
  'banner.at': 'على الساعة {time}',
  'banner.signin.body': 'يعمل تسجيل الدخول حتى لو انقطعت المصالح والمستشفيات الأخرى: حسابك موجود على هذا الجهاز.',

  'signin.place': 'هذا الجهاز',
  'signin.place.body':
    'تحتفظ هذه المصلحة بنسختها الخاصة: تواصل العمل عند انقطاع المصالح الأخرى. بعد 10 دقائق دون نشاط تُقفل الشاشة، ولا يضيع شيء مما أُدخل.',
  'signin.title': 'تسجيل الدخول',
  'signin.id': 'المعرّف',
  'signin.password': 'كلمة المرور',
  'signin.submit': 'دخول',
  'signin.role': 'وظيفتك ومصلحتك مأخوذتان من حسابك.',
  'signin.forgot': 'نسيت كلمة المرور: يعيد مدير المستشفى تعيينها، الهاتف الداخلي 1200.',

  'lock.title': 'الشاشة مقفلة',
  'lock.unlock': 'فتح القفل',
  'lock.when': 'أُقفلت على الساعة {time} بعد 10 دقائق دون نشاط. ما أدخله {name} محفوظ.',
  'lock.other': 'لست أنت؟',
  'lock.switch': 'تغيير المستخدم',
  'lock.switch.effect': ': ستُغلق جلسة {name}، ولا يضيع شيء.',

  'error.wrong': 'المعرّف أو كلمة المرور غير صحيحة.',
  'error.wrong.unlock': 'كلمة المرور غير صحيحة. بعد 5 أخطاء ينتظر هذا الجهاز 5 دقائق.',
  'error.wait': 'محاولات كثيرة: ينتظر هذا الجهاز 5 دقائق.',
  'error.no_access': 'وظيفتك لا تسمح بذلك هنا.',
  'error.offline': 'خادم هذا الجهاز لا يستجيب.',
  'error.unknown': 'حدث خطأ. أعد المحاولة.',

  'mock.tag': 'بيانات تجريبية',

  'department.admission': 'القبول',
  'department.maternity': 'الولادة',
  'department.laboratory': 'المخبر',
  'department.pharmacy': 'الصيدلية',
  'department.radiology': 'الأشعة',
  'department.surgery': 'الجراحة',
  'department.gateway': 'البوابة',

  'role.nurse': 'ممرض',
  'role.nurse.maternity': 'قابلة',
  'role.doctor': 'طبيب',
  'role.admission_clerk': 'عون القبول',
  'role.lab_technician': 'تقني مخبر',
  'role.lab_doctor': 'طبيب مخبري',
  'role.pharmacist': 'صيدلي',
  'role.radiology_staff': 'تقني أشعة',
  'role.guard_director': 'مدير المناوبة',
  'role.administrator': 'المدير',
}
