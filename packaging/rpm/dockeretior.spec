Name:           dockeretior
Version:        1.4.1
Release:        1%{?dist}
Summary:        Docker & Compose TUI with AutoDoctor and OpenTelemetry/Prometheus Exporter
License:        MIT
URL:            https://github.com/mario-ezquerro/dockeretior
Source0:        %{url}/archive/refs/tags/v%{version}.tar.gz

# Permite instalar con: dnf install dockeretior O dnf install dockereitor
Provides:       dockereitor = %{version}-%{release}

BuildRequires:  golang >= 1.26
BuildRequires:  systemd-rpm-macros
Requires:       systemd

%description
Dockeretior (alias dockereitor) unifica en un único binario Go:
- Un panel TUI interactivo para Docker y Docker Compose con AutoDoctor.
- Un daemon OpenTelemetry/Prometheus sin web UI en el puerto de cAdvisor (:8080/metrics)
  que exporta métricas de host (compatibles con node_exporter), de contenedores
  (compatibles con cAdvisor) y diagnósticos AutoDoctor.

%prep
%autosetup -n %{name}-%{version}

%build
CGO_ENABLED=0 go build -ldflags="-s -w" -o bin/%{name} ./cmd/%{name}

%install
install -D -m 0755 bin/%{name} %{buildroot}%{_bindir}/%{name}
ln -s %{name} %{buildroot}%{_bindir}/dockereitor
install -D -m 0644 packaging/systemd/dockeretior.service %{buildroot}%{_unitdir}/dockeretior.service
install -D -m 0644 packaging/config/dockeretior.env %{buildroot}%{_sysconfdir}/sysconfig/dockeretior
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

%changelog
* Mon Dec 28 2026 Mario Ezquerro Saenz <mario-ezquerro@users.noreply.github.com> - 1.4.1-1
- Binarios Linux estáticos (CGO_ENABLED=0) sin dependencia de GLIBC_2.32/GLIBC_2.34

* Sun Dec 27 2026 Mario Ezquerro Saenz <mario-ezquerro@users.noreply.github.com> - 1.4.0-1
- Daemon OpenTelemetry + Prometheus (:8080/metrics) sin web UI (host + contenedores + AutoDoctor)
- Menú principal TUI con control de daemon estilo systemctl
- Empaquetado RPM/DNF con alias Provides: dockereitor y symlink /usr/bin/dockereitor
