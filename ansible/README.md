# Despliegue automatizado de Dockeretior con Ansible

> **Este directorio es un ejemplo de referencia** para mostrar cómo desplegar y configurar **Dockeretior** (alias `dockereitor`) de forma automática e idempotente en múltiples servidores Linux (Rocky Linux, AlmaLinux, RHEL, Fedora) utilizando **Ansible**, **Ansible Vault** y **Prometheus**.

## Contenido del directorio

```text
ansible/
├── README.md                        # Esta guía (despliegue multi-host + cómo funciona dockeretior.conf)
├── dockeretior.conf.example         # Fichero de configuración /etc/dockeretior.conf totalmente comentado
├── inventory.ini.example            # Inventario de ejemplo con varios servidores Docker
├── group_vars/
│   ├── docker_hosts.yml             # Variables no secretas (puerto, intervalos, TLS, firewalld)
│   └── vault.yml.example            # Plantilla de secretos para Ansible Vault
├── templates/
│   ├── dockeretior.conf.j2          # Plantilla Jinja2 para /etc/dockeretior.conf (0600, bcrypt)
│   └── dockeretior.env.j2           # Plantilla Jinja2 para /etc/sysconfig/dockeretior (0644)
├── deploy-dockeretior.yml           # Playbook idempotente completo (RPM + config + firewalld + validación)
└── prometheus-scrape-example.yml    # Configuración de ejemplo para Prometheus (basic_auth / TLS / file_sd)
```

---

## Cómo funciona `/etc/dockeretior.conf`

El daemon OpenTelemetry/Prometheus de Dockeretior usa un fichero YAML con **exactamente el mismo esquema que `web.config.yml` de `prometheus/node_exporter`**, guardado en **`/etc/dockeretior.conf`** con permisos **`0600` (`root:root`)** (a diferencia de `/etc/sysconfig/dockeretior`, que tiene permisos `0644` y solo almacena variables no secretas como el puerto o los intervalos).

Puedes consultar la plantilla comentada incluida aquí mismo en [`dockeretior.conf.example`](./dockeretior.conf.example).

### Regla de comportamiento

| Estado de `/etc/dockeretior.conf` | Comportamiento de `/metrics` y `/` | Comportamiento de `/healthz` |
| :--- | :--- | :--- |
| **`basic_auth_users` tiene ≥ 1 usuario** | Exige **HTTP Basic Auth** verificado con **bcrypt** (`401 Unauthorized` + `WWW-Authenticate: Basic realm="dockeretior"` si faltan o fallan credenciales) | Siempre `200 OK` (`ok`) con cabecera `X-Dockeretior-Auth: basic` para sondas locales |
| **Sin usuarios, comentado o el fichero no existe** | **No pide contraseña** (`200 OK`). El daemon avisa en logs, en la TUI (`Auth OFF`) y en **AutoDoctor** si escucha en red no-loopback | `200 OK` con cabecera `X-Dockeretior-Auth: none` |
| **Fichero explícito (`--web-config`) ausente, ilegible o YAML/hash inválido** | **Fail-closed:** el daemon no arranca hasta corregir el error | — |
| **Contraseña en texto plano en `basic_auth_users`** | **Rechazada:** solo se admiten hashes `bcrypt` (`$2a$`, `$2b$` o `$2y$`) | — |
| **`tls_server_config` definido (`cert_file` + `key_file`)** | Sirve **HTTPS/TLS** (TLS 1.2/1.3) con recarga automática si cambian los certificados en disco y soporte opcional de **mTLS** (`client_ca_file`) | Responde por HTTPS con `X-Dockeretior-TLS: on` |

### Orden de búsqueda del fichero

1. Flag CLI `--web-config <ruta>` (alias: `--auth-config`)
2. Variable de entorno `DOCKERETIOR_WEB_CONFIG` (alias: `DOCKERETIOR_CONF`)
3. `/etc/dockeretior.conf` (ruta estándar en Linux / RPM)
4. `~/.dockeretior/dockeretior.conf` (ruta para macOS o ejecución sin `root`)

### Cómo generar el hash `bcrypt`

- **Con Dockeretior en CLI:**
  ```bash
  dockeretior --daemon-ctl hash-password
  ```
- **O configurar directamente `/etc/dockeretior.conf` (`0600`):**
  ```bash
  sudo dockeretior --daemon-ctl set-auth prometheus
  ```
- **En Ansible (idempotente):**
  Para que Ansible no reescriba `/etc/dockeretior.conf` ni reinicie el servicio en cada ejecución por culpa de un *salt* aleatorio, pasa siempre un *salt* fijo almacenado en Vault (o un hash ya precalculado):
  ```yaml
  {{ vault_dockeretior_metrics_password | password_hash('bcrypt', vault_dockeretior_bcrypt_salt) }}
  ```

---

## Paso a paso: autodespliegue en múltiples máquinas

### 1. Preparar inventario y secretos con Ansible Vault

```bash
cd ansible
cp inventory.ini.example inventory.ini
cp group_vars/vault.yml.example group_vars/vault.yml

# Edita inventory.ini con tus hosts y group_vars/vault.yml con tu clave y salt (22 chars base64 bcrypt)
# Después cifra vault.yml:
ansible-vault encrypt group_vars/vault.yml
```

> **Tip:** si prefieres no depender de `passlib` en el nodo de control de Ansible, genera el hash con `dockeretior --daemon-ctl hash-password` y guárdalo en `vault_dockeretior_metrics_password_hash` dentro de `group_vars/vault.yml`.

### 2. Ajustar variables de grupo (`group_vars/docker_hosts.yml`)

Revisa al menos:
- `dockeretior_metrics_addr`: dirección de escucha (ej. `:8080` o la IP privada de cada servidor).
- `dockeretior_prometheus_cidrs`: lista de IPs/redes autorizadas en `firewalld` para llegar al puerto `:8080`.
- `dockeretior_basic_auth_enabled`: `true` (recomendado).
- `dockeretior_tls_enabled`: `false` o `true` (si activas HTTPS/mTLS con certificados propios o de tu CA interna).

### 3. Simulación (`--check --diff`) y despliegue escalonado

```bash
# 1. Comprobar cambios sin aplicarlos todavía
ansible-playbook -i inventory.ini deploy-dockeretior.yml --ask-vault-pass --check --diff

# 2. Desplegar en toda la flota (el playbook usa serial: 5 por defecto)
ansible-playbook -i inventory.ini deploy-dockeretior.yml --ask-vault-pass
```

El playbook se encarga automáticamente de:
1. Añadir el repositorio DNF oficial de Dockeretior (compatible con `dnf` y `dnf5`).
2. Instalar el paquete `dockereitor` (binario estático sin dependencia de `GLIBC`).
3. Desplegar `/etc/sysconfig/dockeretior` (`0644`) y `/etc/dockeretior.conf` (`0600`, `root:root`, `no_log: true`).
4. Copiar certificados TLS si `dockeretior_tls_enabled: true`.
5. Abrir el puerto en `firewalld` únicamente para `dockeretior_prometheus_cidrs` (si `firewalld` está activo).
6. Habilitar e iniciar `dockeretior.service`.
7. Validar desde cada nodo que:
   - `/healthz` devuelve `200 OK`,
   - `/metrics` sin credenciales devuelve `401 Unauthorized` (si Basic Auth está activo),
   - `/metrics` con credenciales devuelve `200 OK`.

### 4. Configurar Prometheus

Copia los bloques de [`prometheus-scrape-example.yml`](./prometheus-scrape-example.yml) en tu `prometheus.yml` y crea el fichero de contraseña en el servidor Prometheus con permisos estrictos:

```bash
sudo install -d -m 0750 -o root -g prometheus /etc/prometheus/secrets
sudo sh -c 'printf "%s" "TU_CLAVE_SEGURA" > /etc/prometheus/secrets/dockeretior.pass'
sudo chown root:prometheus /etc/prometheus/secrets/dockeretior.pass
sudo chmod 0640 /etc/prometheus/secrets/dockeretior.pass
```

### 5. Verificación manual desde red o desde el nodo

```bash
# Sondas locales (siempre 200 OK)
curl -fsS http://127.0.0.1:8080/healthz

# Sin contraseña -> debe devolver HTTP 401
curl -i http://10.0.0.11:8080/metrics

# Con Basic Auth -> debe devolver HTTP 200 con métricas node_*, container_* y dockeretior_*
curl -fsS -u prometheus:TU_CLAVE_SEGURA http://10.0.0.11:8080/metrics | grep -E '^(node_|container_|dockeretior_)' | head -n 20
```

### 6. Rotar la contraseña en toda la flota

1. Actualiza `vault_dockeretior_metrics_password` (y el `salt` o `vault_dockeretior_metrics_password_hash`) con `ansible-vault edit group_vars/vault.yml`.
2. Reejecuta `ansible-playbook -i inventory.ini deploy-dockeretior.yml --ask-vault-pass`.
3. Actualiza `/etc/prometheus/secrets/dockeretior.pass` en Prometheus (no hace falta reiniciar si Prometheus relee `password_file` en cada *scrape*).
