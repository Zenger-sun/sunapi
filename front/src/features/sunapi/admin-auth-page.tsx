import { useEffect, useMemo, useState, type FormEvent } from 'react'
import { useMutation } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { AlertCircle, KeyRound, Loader2, ShieldCheck } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfig } from '@/hooks/use-system-config'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  adminAuthErrorMessage,
  loginAdmin,
  setupAdmin,
  type AdminCredentials,
} from './auth-api'

type AdminAuthMode = 'setup' | 'login'

interface AdminAuthPageProps {
  mode: AdminAuthMode
}

const ADMIN_USERNAME = 'admin'

export function AdminAuthPage({ mode }: AdminAuthPageProps) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const { systemName, logo } = useSystemConfig()
  const { auth } = useAuthStore()
  const [password, setPassword] = useState('')
  const [confirmPassword, setConfirmPassword] = useState('')
  const [setupToken, setSetupToken] = useState('')
  const [errorText, setErrorText] = useState('')

  const isSetup = mode === 'setup'

  useEffect(() => {
    setErrorText('')
    setPassword('')
    setConfirmPassword('')
    setSetupToken('')
  }, [mode])

  const copy = useMemo(
    () =>
      isSetup
        ? {
            icon: ShieldCheck,
            title: t('First-time admin password setup'),
            description: t(
              'The local service is not initialized yet. Create a login password for the admin account.'
            ),
            helper: t(
              'You will use this password to enter the console and playground later.'
            ),
            submit: t('Create and enter console'),
            success: t('Admin password has been set'),
          }
        : {
            icon: KeyRound,
            title: t('Admin sign in'),
            description: t(
              'Use the password created during first setup to enter the local console.'
            ),
            helper: t('This local system keeps only the admin account.'),
            submit: t('Enter console'),
            success: t('Signed in successfully!'),
          },
    [isSetup, t]
  )

  const handleSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const nextPassword = password.trim()
    setErrorText('')

    if (!nextPassword) {
      setErrorText(
        isSetup
          ? t('Please set an admin password')
          : t('Please enter the admin password')
      )
      return
    }
    if (isSetup && new TextEncoder().encode(nextPassword).length < 12) {
      setErrorText(t('Admin password must contain at least 12 bytes'))
      return
    }
    if (new TextEncoder().encode(nextPassword).length > 72) {
      setErrorText(t('Admin password must be at most 72 bytes'))
      return
    }
    if (isSetup && nextPassword !== confirmPassword.trim()) {
      setErrorText(t('The two passwords do not match'))
      return
    }

    mutation.mutate({
      username: ADMIN_USERNAME,
      password: nextPassword,
      ...(isSetup && setupToken.trim() ? { setup_token: setupToken.trim() } : {}),
    })
  }

  const mutation = useMutation({
    mutationFn: (credentials: AdminCredentials) =>
      isSetup ? setupAdmin(credentials) : loginAdmin(credentials),
    onSuccess: (user) => {
      auth.setUser(user)
      toast.success(copy.success)
      navigate({ to: '/dashboard', replace: true })
    },
    onError: (error) => {
      setErrorText(
        adminAuthErrorMessage(
          error,
          isSetup ? t('Failed to set admin password') : t('Sign in failed'),
          t
        )
      )
    },
  })

  const loading = mutation.isPending
  const Icon = copy.icon

  return (
    <main className='bg-background relative flex min-h-svh items-center justify-center px-4 py-10'>
      <Link
        to='/home'
        className='focus-visible:ring-ring/40 hover:bg-accent absolute top-6 left-6 inline-flex items-center gap-2 rounded-md px-1.5 py-1 text-sm font-semibold transition-colors outline-none focus-visible:ring-2'
        aria-label={t('Back to Home')}
      >
        <img
          src={logo}
          alt='SunAPI'
          className='size-7 rounded-md object-cover'
        />
        <span>{systemName || 'SunAPI'}</span>
      </Link>

      <Card className='w-full max-w-sm rounded-lg'>
        <CardHeader className='gap-3'>
          <div className='flex items-center gap-3'>
            <div className='border-border bg-muted flex size-10 items-center justify-center rounded-lg border'>
              <Icon className='size-5' />
            </div>
            <div className='min-w-0'>
              <CardTitle className='truncate'>{copy.title}</CardTitle>
              <CardDescription className='truncate'>
                {systemName || 'SunAPI'}
              </CardDescription>
            </div>
          </div>
          <CardDescription>{copy.description}</CardDescription>
        </CardHeader>
        <CardContent>
          <form className='space-y-4' onSubmit={handleSubmit}>
            <div className='bg-muted/40 rounded-lg border px-3 py-2 text-sm'>
              <span className='text-muted-foreground'>
                {t('Admin account')}
              </span>
              <span className='ml-2 font-medium'>{ADMIN_USERNAME}</span>
            </div>

            <div className='space-y-2'>
              <Label htmlFor='admin-password'>
                {isSetup ? t('Set password') : t('Password')}
              </Label>
              <Input
                id='admin-password'
                type='password'
                value={password}
                autoComplete={isSetup ? 'new-password' : 'current-password'}
                placeholder={
                  isSetup
                    ? t('At least 12 bytes, at most 72 bytes')
                    : t('Please enter the admin password')
                }
                onChange={(event) => setPassword(event.target.value)}
                disabled={loading}
              />
            </div>

            {isSetup && (
              <div className='space-y-2'>
                <Label htmlFor='admin-setup-token'>
                  {t('Remote setup token, when required')}
                </Label>
                <Input
                  id='admin-setup-token'
                  type='password'
                  value={setupToken}
                  autoComplete='off'
                  placeholder={t('SUNAPI_SETUP_TOKEN')}
                  onChange={(event) => setSetupToken(event.target.value)}
                  disabled={loading}
                />
                <p className='text-muted-foreground text-xs'>
                  {t('Remote first-time setup requires the token configured on the server. Local loopback setup can leave this empty.')}
                </p>
              </div>
            )}

            {isSetup && (
              <div className='space-y-2'>
                <Label htmlFor='admin-password-confirm'>
                  {t('Confirm password')}
                </Label>
                <Input
                  id='admin-password-confirm'
                  type='password'
                  value={confirmPassword}
                  autoComplete='new-password'
                  placeholder={t('Enter the admin password again')}
                  onChange={(event) => setConfirmPassword(event.target.value)}
                  disabled={loading}
                />
              </div>
            )}

            {errorText && (
              <Alert variant='destructive'>
                <AlertCircle className='size-4' />
                <AlertDescription>{errorText}</AlertDescription>
              </Alert>
            )}

            <Button type='submit' className='w-full' disabled={loading}>
              {loading && <Loader2 className='size-4 animate-spin' />}
              {copy.submit}
            </Button>
          </form>

          <p className='text-muted-foreground mt-4 text-center text-xs'>
            {copy.helper}
          </p>
        </CardContent>
      </Card>
    </main>
  )
}
