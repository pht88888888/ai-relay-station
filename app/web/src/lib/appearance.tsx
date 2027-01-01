import { createContext, useContext, useEffect, useState, type CSSProperties, type ReactNode } from 'react'

type Mode = 'plain' | 'wallpaper'

function savedMode(): Mode | null {
  try {
    const value = localStorage.getItem('jiuling-background')
    return value === 'plain' || value === 'wallpaper' ? value : null
  } catch { return null }
}

const WallpaperContext = createContext<{ mode: Mode; setMode: (v: Mode) => void; custom: boolean; url?: string; save: (file?: File) => Promise<void> }>({ mode: 'plain', setMode: () => {}, custom: false, save: async () => {} })
const formats = ['image/jpeg', 'image/png', 'image/webp', 'image/avif']
const maxBytes = 10 * 1024 * 1024

async function openStorage(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const request = indexedDB.open('jiuling-appearance', 1)
    request.onupgradeneeded = () => request.result.createObjectStore('settings')
    request.onerror = () => reject(new Error('此浏览器无法保存壁纸'))
    request.onsuccess = () => resolve(request.result)
  })
}

async function loadWallpaper(): Promise<Blob | undefined> {
  const db = await openStorage()
  try {
    return await new Promise((resolve, reject) => {
      const request = db.transaction('settings', 'readonly').objectStore('settings').get('wallpaper')
      request.onsuccess = () => resolve(request.result instanceof Blob ? request.result : undefined)
      request.onerror = () => reject(request.error)
    })
  } finally {
    db.close()
  }
}

async function persistWallpaper(file?: Blob) {
  const db = await openStorage()
  try {
    await new Promise<void>((resolve, reject) => {
      const transaction = db.transaction('settings', 'readwrite')
      const settings = transaction.objectStore('settings')
      transaction.oncomplete = () => resolve()
      transaction.onabort = () => reject(new Error('保存失败，请检查浏览器存储空间'))
      if (file) settings.put(file, 'wallpaper')
      else settings.delete('wallpaper')
    })
  } finally {
    db.close()
  }
}

async function validateWallpaper(file: File) {
  if (!formats.includes(file.type)) throw new Error('请选择 JPG、PNG、WebP 或 AVIF 图片')
  if (file.size > maxBytes) throw new Error('图片不能超过 10 MB')
  const src = URL.createObjectURL(file)
  try {
    const img = new Image()
    img.src = src
    await img.decode()
    if (img.naturalWidth * img.naturalHeight > 32_000_000) throw new Error('图片尺寸太大，请缩小后再试')
  } catch (error) {
    if (error instanceof DOMException) throw new Error('无法读取这张图片，请换一张试试')
    throw error
  } finally {
    URL.revokeObjectURL(src)
  }
}

export function Appearance({ children }: { children: ReactNode }) {
  const [choice, setChoice] = useState(savedMode)
  function setMode(value: Mode) {
    setChoice(value)
    try { localStorage.setItem('jiuling-background', value) } catch { /* 仅本次生效 */ }
  }
  const [file, setFile] = useState<Blob>()
  const [url, setUrl] = useState<string>()
  useEffect(() => {
    let disposed = false
    loadWallpaper().then((result) => { if (!disposed) setFile(result) }).catch(() => {})
    return () => { disposed = true }
  }, [])
  useEffect(() => {
    if (!file) {
      setUrl(undefined)
      return
    }
    const next = URL.createObjectURL(file)
    setUrl(next)
    return () => URL.revokeObjectURL(next)
  }, [file])

  async function save(next?: File) {
    if (next) await validateWallpaper(next)
    await persistWallpaper(next)
    setFile(next)
    setMode('wallpaper')
  }

  const mode = choice ?? (file ? 'wallpaper' : 'plain')
  return (
    <WallpaperContext.Provider value={{ mode, setMode, custom: Boolean(file), url, save }}>
      <div aria-hidden className="ambient-backdrop" data-mode={mode} style={url ? { '--local-wallpaper': `url("${url}")` } as CSSProperties : undefined} />
      {children}
    </WallpaperContext.Provider>
  )
}

export const useWallpaper = () => useContext(WallpaperContext)
