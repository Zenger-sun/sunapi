const ADMIN_SESSION_TOKEN_STORAGE_KEY = 'sunapi_admin_session_token'
let adminSessionToken = ''

export function saveAdminSessionToken(token: unknown) {
  if (typeof token === 'string' && token.trim()) {
    adminSessionToken = token.trim()
  }
  clearLegacyAdminSessionToken()
}

export function clearAdminSessionToken() {
  adminSessionToken = ''
  clearLegacyAdminSessionToken()
}

export function getAdminSessionToken() {
  clearLegacyAdminSessionToken()
  return adminSessionToken
}

function clearLegacyAdminSessionToken() {
  if (typeof window === 'undefined') return
  try {
    window.localStorage.removeItem(ADMIN_SESSION_TOKEN_STORAGE_KEY)
  } catch {
    // The HttpOnly session cookie remains available when storage is disabled.
  }
}
