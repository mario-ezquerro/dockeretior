Name:           dockeretior
Version:        1.7.3
Release:        1%{?dist}
Summary:        Docker & Compose TUI with Network Analysis, Notepad, AutoDoctor and OpenTelemetry/Prometheus Exporter
License:        MIT
URL:            https://github.com/mario-ezquerro/dockeretior
Source0:        %{url}/archive/refs/tags/v%{version}.tar.gz

# Permite instalar con: dnf install dockeretior O dnf install dockereitor
Provides:       dockereitor = %{version}-%{release}

BuildRequires:  golang >= 1.26
BuildRequires:  systemd-rpm-macros
Requires:       systemd

%description
Dockeretior (alias dockereitor) unifica en un único binario Go estático:
- Supervisor PTY residente por defecto en sesiones SSH (/etc/profile.d/zz-dockeretior.sh).
- Menú flotante centrado sobre la shell con paleta clásica azul de 16 colores y teclas F1-F10.
- Análisis profundo de red por contenedor (sockets TCP/UDP, peers, tráfico RX/TX, puertos, DNS, rutas, ARP y anomalías).
- Editor de texto integrado Notepad (F1-F10, explorador de ficheros, búsqueda y deshacer).
- Panel TUI para Docker y Docker Compose con AutoDoctor.
- Daemon OpenTelemetry/Prometheus sin web UI en el puerto de cAdvisor (:8080/metrics).

%prep
%autosetup -n %{name}-%{version}

%build
CGO_ENABLED=0 go build -ldflags="-s -w" -o bin/%{name} ./cmd/%{name}

%install
install -D -m 0755 bin/%{name} %{buildroot}%{_bindir}/%{name}
ln -s %{name} %{buildroot}%{_bindir}/dockereitor
install -D -m 0644 packaging/systemd/dockeretior.service %{buildroot}%{_unitdir}/dockeretior.service
install -D -m 0644 packaging/config/dockeretior.env %{buildroot}%{_sysconfdir}/sysconfig/dockeretior
install -D -m 0600 packaging/config/dockeretior.conf %{buildroot}%{_sysconfdir}/dockeretior.conf
install -D -m 0644 packaging/profile/zz-dockeretior.sh %{buildroot}%{_sysconfdir}/profile.d/zz-dockeretior.sh
install -D -m 0644 LICENSE %{buildroot}%{_licensedir}/%{name}/LICENSE
install -D -m 0644 README.md %{buildroot}%{_docdir}/%{name}/README.md
install -D -m 0644 docs/PROMETHEUS.md %{buildroot}%{_docdir}/%{name}/PROMETHEUS.md

%post
%systemd_post dockeretior.service

%preun
%systemd_preun dockeretior.service

%postun
%systemd_postun_with_restart dockeretior.service

%files
%license LICENSE
%doc README.md docs/PROMETHEUS.md
%{_bindir}/dockeretior
%{_bindir}/dockereitor
%{_unitdir}/dockeretior.service
%config(noreplace) %{_sysconfdir}/sysconfig/dockeretior
%attr(0600,root,root) %config(noreplace) %{_sysconfdir}/dockeretior.conf
%config(noreplace) %{_sysconfdir}/profile.d/zz-dockeretior.sh

%changelog
* Thu Dec 31 2026 Mario Ezquerro Saenz <mario-ezquerro@users.noreply.github.com> - 1.7.3-1
- Al pulsar Esc en Contenedores y Métricas (F2), tanto en vista normal como sin conexión a Docker, vuelve al Menú Principal como el resto de opciones (F10/q siguen ocultando a la shell)

* Tue Dec 29 2026 Mario Ezquerro Saenz <mario-ezquerro@users.noreply.github.com> - 1.7.1-1
- Nueva opción explícita en el menú principal: F9 / [x] / Ctrl+Q ("Salir y Quitar Residente") separada de F10 / Esc ("Ocultar (Seguir Residente)")
- Al quitar de residente en sesiones SSH (--login-shell), transfiere a una shell interactiva limpia sin cerrar la conexión SSH y conservando el directorio actual

* Tue Dec 29 2026 Mario Ezquerro Saenz <mario-ezquerro@users.noreply.github.com> - 1.7.0-1
- Seguridad compatible con node_exporter en /etc/dockeretior.conf (0600): Basic Auth (bcrypt obligatorio) y TLS/mTLS opcional
- Nuevos comandos CLI --web-config, --daemon-ctl set-auth, remove-auth y hash-password
- Indicadores de seguridad en TUI, sondas HTTP/HTTPS locales y aviso en AutoDoctor si /metrics está expuesto sin Basic Auth
- Directorio ansible/ con playbook idempotente multi-host, plantillas Jinja2 y documentación completa de /etc/dockeretior.conf

* Tue Dec 29 2026 Mario Ezquerro Saenz <mario-ezquerro@users.noreply.github.com> - 1.6.1-1
- Pulido visual en Análisis de Red: columnas SERV/PROC responsivas y formato compacto PKTS (RX/TX) sin recortes
- Eliminadas etiquetas fijas genéricas para puertos 3000 y 5000 en la tabla de servicios conocidos

* Mon Dec 28 2026 Mario Ezquerro Saenz <mario-ezquerro@users.noreply.github.com> - 1.6.0-1
- Nuevo módulo de análisis de red por contenedor (TUI F8/w con 4 pestañas y CLI --net [contenedor])
- Inspección directa de /proc/<pid>/net (con fallback exec), resolución de peers Docker/DNS, tasas RX/TX y detección de anomalías
- Nuevas métricas OpenTelemetry/Prometheus de errores, drops, sockets por estado, conexiones externas y retransmisiones TCP

* Mon Dec 28 2026 Mario Ezquerro Saenz <mario-ezquerro@users.noreply.github.com> - 1.5.2-1
- Menú flotante superpuesto directamente sobre el texto real de la shell (sin borrar el fondo)
- Conserva el estado completo de la TUI y del editor Notepad al ocultar y volver a activar
- Limpieza de referencias a marcas de terceros en textos, ayuda y documentación

* Mon Dec 28 2026 Mario Ezquerro Saenz <mario-ezquerro@users.noreply.github.com> - 1.5.1-1
- Detección y cambio automático/interactivo de puerto cuando :8080 está ocupado
- Nuevas opciones CLI --port-telemetry, --port-telemetri, --auto-port, --daemon-ctl set-port y --help en español
- Modal interactivo [p] en la TUI para cambiar el puerto de telemetría

* Mon Dec 28 2026 Mario Ezquerro Saenz <mario-ezquerro@users.noreply.github.com> - 1.5.0-1
- Modo residente por defecto en sesiones SSH interactivas (/etc/profile.d/zz-dockeretior.sh)
- Paleta clásica DOS de 16 colores y menú principal centrado (F1-F10)
- Editor de texto integrado Notepad con teclas de función F1-F10 y persistencia en supervisor

* Mon Dec 28 2026 Mario Ezquerro Saenz <mario-ezquerro@users.noreply.github.com> - 1.4.1-1
- Binarios Linux estáticos (CGO_ENABLED=0) sin dependencia de GLIBC_2.32/GLIBC_2.34

* Sun Dec 27 2026 Mario Ezquerro Saenz <mario-ezquerro@users.noreply.github.com> - 1.4.0-1
- Daemon OpenTelemetry + Prometheus (:8080/metrics) sin web UI (host + contenedores + AutoDoctor)
- Menú principal TUI con control de daemon estilo systemctl
- Empaquetado RPM/DNF con alias Provides: dockereitor y symlink /usr/bin/dockereitor
