/** The component's fonts come from this app. Without this it asks a public host for them. */
Object.assign(window, { EXCALIDRAW_ASSET_PATH: new URL('/colab/board/', location.href).href });
