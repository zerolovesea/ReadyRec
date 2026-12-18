import { createRoot } from 'react-dom/client'
import '@xyflow/react/dist/style.css'
import '@fontsource-variable/instrument-sans'
import './studio.css'
import './journey.css'
import './activity.css'
import './motion.css'
import { Studio } from './Studio'
const root = document.getElementById('root')
if (root) createRoot(root).render(<Studio />)
