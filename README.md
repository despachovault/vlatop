# vlatop

Escritorio web ligero y modular en **Go** sobre contenedores de sistema **Debian** gestionados por **Incus**.

## Características (Fase 1)

- **Un único binario Go** con módulos bien separados y frontend embebido (`//go:embed web`):
  - `internal/incus`: único módulo que habla con Incus (o backend `--mock` para pruebas locales).
  - `internal/auth`: login de usuarios (bcrypt), sesiones `HttpOnly; SameSite=Strict`, rate limiting y **tokens `/admin` de 7 días** generados desde CLI (guardados solo con hash SHA-256).
  - `internal/desktop`: servidor HTTP, WebSocket de terminal, explorador de archivos acotado a `/home/<usuario>`, bloc de notas y apagado automático por inactividad (1 hora).
  - `internal/store`: SQLite puro en Go (`modernc.org/sqlite`, sin CGO).
- **Cuotas por usuario**:
  - Disco **Btrfs dinámico** de 10 GB por usuario (configurable en `/admin`).
  - Mismo **username** del login dentro del contenedor Debian (sin permisos `sudo`).
  - Límite duro de **RAM** (`limits.memory.enforce=hard`) y **CPU** (`limits.cpu`).
- **Debian estable fijada**: `vlatop init` detecta la última versión estable de Debian (descartando `testing`, `unstable`, `sid`, `beta`) y la fija hasta que el admin la cambie en `/admin`.

## Uso rápido

```bash
# Compilar
go build -o vlatop ./cmd/vlatop

# Inicializar (añade --mock si quieres probar sin Incus)
./vlatop init --mock

# Generar token /admin válido por 1 semana
./vlatop admin token create --label "portatil"

# Arrancar servidor
./vlatop serve --mock --listen :8080
```

- Escritorio web: `http://localhost:8080/`
- Panel de administración (solo token CLI): `http://localhost:8080/admin`
- Listar/revocar tokens:
  - `./vlatop admin token list`
  - `./vlatop admin token revoke <id|all>`