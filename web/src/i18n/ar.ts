import type { TextKey } from './fr'

// Wording to be checked by an Arabic-speaking teammate before the demo (#37).
export const ar: Record<TextKey, string> = {
  'language.fr': 'Français',
  'language.ar': 'العربية',

  'banner.offline.title': 'وضع عدم الاتصال',
  'banner.offline.body': 'العمل المحلي مستمر على هذا الجهاز. تُرسل العناصر عند عودة الشبكة.',
  'banner.department.title': '{name} لا تستجيب',
  'banner.department.body': 'العمل المحلي مستمر. ستنتظر الطلبات عودتها.',
  'banner.departments.title': '{count} مصالح لا تستجيب',
  'banner.nosave.title': 'تعذّر الحفظ على هذا الجهاز',
  'banner.nosave.body': 'دوّن على الورق. ستُدخل البيانات عند عودة الخادم.',
  'banner.back.title': 'عادت الشبكة',
  'banner.back.body': 'تُرسل الآن العناصر المنتظرة.',
  'banner.back.action': 'فهمت',
  'banner.since': 'منذ {time}',
  'banner.at': 'على الساعة {time}',
  'banner.signin.body': 'تسجيل الدخول يعمل دون شبكة: حسابك موجود على خادم المستشفى.',

  'signin.place': 'هذا الجهاز',
  'signin.place.body':
    'تبقى ملفات هذا الجهاز على خادم المستشفى. بعد 10 دقائق دون نشاط تُقفل الشاشة، ولا يضيع ما تم إدخاله.',
  'signin.title': 'تسجيل الدخول',
  'signin.id': 'المعرّف',
  'signin.password': 'كلمة المرور',
  'signin.submit': 'دخول',
  'signin.role': 'وظيفتك ومصلحتك مأخوذتان من حسابك.',
  'signin.forgot': 'نسيت كلمة المرور: يعيد مدير المستشفى تعيينها، الهاتف الداخلي 1200.',

  'lock.title': 'الشاشة مقفلة',
  'lock.body': 'لم يُفقد أي شيء. أدخل كلمة المرور للمتابعة.',
  'lock.unlock': 'فتح',
  'lock.switch': 'تغيير المستخدم (يمحو الإدخال)',

  'error.wrong': 'المعرّف أو كلمة المرور غير صحيحة.',
  'error.wait': 'محاولات كثيرة. انتظر 5 دقائق.',
  'error.no_access': 'وظيفتك لا تسمح بذلك.',
  'error.offline': 'خادم هذا الجهاز لا يستجيب.',
  'error.unknown': 'حدث خطأ. أعد المحاولة.',

  'mock.tag': 'بيانات تجريبية',

  'department.admission': 'القبول',
  'department.maternity': 'الولادة',
  'department.laboratory': 'المخبر',
  'department.pharmacy': 'الصيدلية',
  'department.radiology': 'الأشعة',
  'department.surgery': 'الجراحة',
  'department.gateway': 'الشبكة',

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
