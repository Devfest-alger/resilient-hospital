import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createHashRouter, Navigate } from 'react-router'
import { RouterProvider } from 'react-router/dom'
import { MockTag } from '../components/MockTag/MockTag'
import { LanguageProvider } from '../i18n/i18n'
import { Home } from '../screens/Home'
import { NetworkScreen } from '../screens/network/NetworkScreen'
import { SignIn } from '../screens/sign-in/SignIn'
import { SessionProvider, useSession } from '../session/SessionProvider'
import { Shell } from './Shell'

// The node is on the LAN, not the internet: never wait for navigator.onLine.
const queryClient = new QueryClient({
  defaultOptions: {
    queries: { networkMode: 'always', retry: false },
    mutations: { networkMode: 'always', retry: false },
  },
})

// Hash routes: the Go server serves one page and needs no fallback.
const router = createHashRouter([
  {
    element: <Shell />,
    children: [
      { index: true, element: <Home /> },
      { path: 'network', element: <NetworkScreen /> },
    ],
  },
  { path: '*', element: <Navigate to="/" replace /> },
])

function Screens() {
  const { status } = useSession()
  if (status === 'loading') return null
  if (status === 'signed-out') return <SignIn />
  return <RouterProvider router={router} />
}

export function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <LanguageProvider>
        <SessionProvider>
          <Screens />
          <MockTag />
        </SessionProvider>
      </LanguageProvider>
    </QueryClientProvider>
  )
}
