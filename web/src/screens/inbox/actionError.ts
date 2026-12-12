import { ApiError } from '../../api/client'
import type { TextKey } from '../../i18n/fr'

// What a failed action says under the buttons (screens.md §7): a refusal by
// role says so; a node that does not answer says so; anything else asks to
// try again. Nothing changed on the screen: it shows only what succeeded.
export function actionError(error: unknown): TextKey {
  if (error instanceof ApiError) {
    if (error.code === 'no_access') return 'error.no_access'
    if (error.code === 'offline') return 'error.offline'
  }
  return 'error.unknown'
}
