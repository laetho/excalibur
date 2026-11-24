import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import App from './App.tsx'
import { installExternalLinkHandler } from './externalLinks'
import './index.css'

// Excalidraw's fonts are bundled with the app (see vite.config.ts) and served from the app's own origin.
window.EXCALIDRAW_ASSET_PATH = '/excalidraw-assets/'

// Install before the first render, so no link can reach the webview unhandled.
installExternalLinkHandler()

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <App />
  </StrictMode>,
)
