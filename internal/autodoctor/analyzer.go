package autodoctor

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/mario-ezquerro/dockeretior/internal/docker"
	"github.com/mario-ezquerro/dockeretior/internal/history"
)

// AuditOptions configures optional behaviors of an AutoDoctor audit.
type AuditOptions struct {
	HistoryPath          string
	DisableHistory       bool
	TelemetryExposedAddr string
}

// ComputeHealthScore computes the global health score (0-100), label, and badge from a list of issues.
func ComputeHealthScore(issues []Issue) (score int, label string, badge string) {
	score = 100
	for _, iss := range issues {
		switch iss.Severity {
		case SeverityCritical:
			score -= 15
		case SeverityWarning:
			score -= 5
		case SeverityInfo:
			score -= 2
		}
	}
	if score < 0 {
		score = 0
	}

	if score >= 85 {
		return score, "Excelente", "🟢"
	} else if score >= 65 {
		return score, "Precaución", "🟡"
	}
	return score, "Crítico", "🔴"
}

// RunAudit performs a full system, container, storage, and security health check using default history storage.
func RunAudit(ctx context.Context, cli docker.API) (*HealthReport, error) {
	return RunAuditWithOptions(ctx, cli, AuditOptions{})
}

// RunAuditWithOptions performs a full health check with configurable history persistence.
func RunAuditWithOptions(ctx context.Context, cli docker.API, opts AuditOptions) (*HealthReport, error) {
	if cli == nil {
		return nil, fmt.Errorf("docker client not available")
	}

	now := time.Now()
	report := &HealthReport{
		GeneratedAt: now,
	}

	var issues []Issue

	// 1. Inspect Docker Host and Server Info
	serverInfo, err := cli.ServerInfo(ctx)
	engineStatus := SeverityOK
	engineSummary := "Docker Daemon activo y respondiendo normalmente."
	if err != nil {
		engineStatus = SeverityCritical
		engineSummary = fmt.Sprintf("Error conectando con el socket Docker: %v", err)
		issues = append(issues, Issue{
			ID:             "issue_engine_down",
			Category:       CategoryHost,
			Severity:       SeverityCritical,
			Title:          "Docker Daemon no responde",
			Target:         "Docker Host",
			Description:    "No se puede comunicar con el motor Docker local.",
			RootCause:      err.Error(),
			Recommendation: "Verifica que el servicio Docker está iniciado (systemctl status docker).",
			Timestamp:      now,
		})
	} else {
		engineSummary = fmt.Sprintf("Docker v%s (%s), %d CPUs, %.1f GB RAM.",
			serverInfo.ServerVersion, serverInfo.OperatingSystem,
			serverInfo.NCPU, float64(serverInfo.MemTotal)/(1024*1024*1024))
	}

	// 2. Containers Inspection and Deep Diagnostics (single inspect per container)
	containers, containerListErr := cli.ListContainers(ctx, true)
	if containerListErr != nil {
		issues = append(issues, Issue{
			ID: "container_list_failed", Category: CategoryContainer, Severity: SeverityCritical,
			Title: "No se pudo consultar la lista de contenedores", Target: "Docker Host",
			Description:    "La auditoría no pudo enumerar los contenedores del daemon.",
			RootCause:      containerListErr.Error(),
			Recommendation: "Comprueba el estado del daemon Docker y los permisos del socket.",
			Timestamp:      now,
		})
	}
	report.ContainersTotal = len(containers)

	var runningCount, stoppedCount int
	var restartLoopCount, oomCount, execErrCount, unhealthyCount, securityCount int
	var hasCriticalSecurity bool
	inspectByID := make(map[string]types.ContainerJSON, len(containers))

	for _, c := range containers {
		isRun := strings.ToLower(c.State) == "running"
		if isRun {
			runningCount++
		} else {
			stoppedCount++
		}

		name := "unnamed"
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}

		inspect, err := cli.InspectContainer(ctx, c.ID)
		if err != nil {
			continue
		}
		inspectByID[c.ID] = inspect

		shortID := c.ID[:min(12, len(c.ID))]

		// Check 1: OOM Killer vs SIGKILL (Exit Code 137)
		if inspect.State != nil && inspect.State.OOMKilled {
			oomCount++
			memLimitStr := "Sin límite específico"
			if inspect.HostConfig != nil && inspect.HostConfig.Memory > 0 {
				memLimitStr = docker.FormatBytes(uint64(inspect.HostConfig.Memory))
			}
			issues = append(issues, Issue{
				ID:             fmt.Sprintf("oom_%s", shortID),
				Category:       CategoryContainer,
				Severity:       SeverityCritical,
				Title:          fmt.Sprintf("Contenedor '%s' terminado por OOM Killer (Exit 137)", name),
				Target:         name,
				Description:    fmt.Sprintf("El proceso principal en '%s' fue eliminado por falta de memoria.", name),
				RootCause:      fmt.Sprintf("Presión excesiva de memoria física. El contenedor alcanzó el límite cgroup fijado (%s).", memLimitStr),
				Recommendation: "Incrementa el parámetro 'memory' en compose.yml o investiga fugas de memoria en la aplicación.",
				Timestamp:      now,
			})
		} else if inspect.State != nil && !inspect.State.Running && inspect.State.ExitCode == 137 {
			issues = append(issues, Issue{
				ID:             fmt.Sprintf("sigkill_%s", shortID),
				Category:       CategoryContainer,
				Severity:       SeverityWarning,
				Title:          fmt.Sprintf("Contenedor '%s' detenido abruptamente con SIGKILL (Exit 137)", name),
				Target:         name,
				Description:    fmt.Sprintf("El proceso en '%s' recibió SIGKILL sin flag OOMKilled activo.", name),
				RootCause:      "Suele deberse a un 'docker kill' manual o a que 'docker stop' superó el tiempo de espera antes de terminar.",
				Recommendation: "Revisa si la aplicación captura SIGTERM correctamente para realizar un apagado ordenado.",
				Timestamp:      now,
			})
		}

		// Check 2: Restart Loop
		if inspect.RestartCount > 3 || (inspect.State != nil && inspect.State.Restarting) {
			restartLoopCount++
			lastErr := ""
			if inspect.State != nil {
				lastErr = inspect.State.Error
				if lastErr == "" && inspect.State.ExitCode != 0 {
					lastErr = fmt.Sprintf("Exit Code %d", inspect.State.ExitCode)
				}
			}
			issues = append(issues, Issue{
				ID:             fmt.Sprintf("restart_loop_%s", shortID),
				Category:       CategoryContainer,
				Severity:       SeverityCritical,
				Title:          fmt.Sprintf("Bucle continuo de reinicios en '%s' (%d caídas)", name, inspect.RestartCount),
				Target:         name,
				Description:    fmt.Sprintf("El servicio '%s' se está reiniciando constantemente.", name),
				RootCause:      fmt.Sprintf("El contenedor muere a los pocos segundos de arrancar. Causa reportada: %s.", lastErr),
				Recommendation: "Revisa los registros recientes del contenedor (pulsa F3) para depurar la excepción o configuración errónea.",
				Timestamp:      now,
			})
		}

		// Check 3: Entrypoint / Binary Not Found (Exit 126 / 127)
		if inspect.State != nil && (inspect.State.ExitCode == 126 || inspect.State.ExitCode == 127) {
			execErrCount++
			issues = append(issues, Issue{
				ID:             fmt.Sprintf("exec_err_%s", shortID),
				Category:       CategoryContainer,
				Severity:       SeverityCritical,
				Title:          fmt.Sprintf("Ejecutable o script no encontrado en '%s' (Exit %d)", name, inspect.State.ExitCode),
				Target:         name,
				Description:    "El contenedor no pudo iniciar porque el comando CMD o ENTRYPOINT falló.",
				RootCause:      "El archivo binario o script especificado no existe dentro de la imagen o no tiene permisos de ejecución ('chmod +x').",
				Recommendation: "Verifica la ruta en el Dockerfile o docker-compose.yml y asegúrate de que el intérprete (/bin/sh o /bin/bash) existe en la imagen base.",
				Timestamp:      now,
			})
		}

		// Check 4: Unhealthy Healthcheck
		if inspect.State != nil && inspect.State.Health != nil && inspect.State.Health.Status == "unhealthy" {
			unhealthyCount++
			issues = append(issues, Issue{
				ID:             fmt.Sprintf("unhealthy_%s", shortID),
				Category:       CategoryContainer,
				Severity:       SeverityWarning,
				Title:          fmt.Sprintf("Healthcheck en fallo continuo en '%s'", name),
				Target:         name,
				Description:    "El contenedor está en ejecución pero su comprobación de salud está fallando.",
				RootCause:      fmt.Sprintf("El comando de comprobación configurado devolvió fallo (%d fallos consecutivos).", inspect.State.Health.FailingStreak),
				Recommendation: "Comprueba el endpoint interno o script de healthcheck definido en el contenedor.",
				Timestamp:      now,
			})
		}

		// Check 5: Security - Privileged Container
		if inspect.HostConfig != nil && inspect.HostConfig.Privileged {
			securityCount++
			hasCriticalSecurity = true
			issues = append(issues, Issue{
				ID:             fmt.Sprintf("sec_priv_%s", shortID),
				Category:       CategorySecurity,
				Severity:       SeverityCritical,
				Title:          fmt.Sprintf("Contenedor '%s' en modo privilegiado (--privileged)", name),
				Target:         name,
				Description:    "El contenedor tiene acceso irrestricto a los dispositivos y kernel del host.",
				RootCause:      "Modo privilegiado habilitado, eliminando el aislamiento de seguridad estándar de Docker.",
				Recommendation: "Retira 'privileged: true' y asigna solo las capacidades Linux requeridas ('cap_add').",
				Timestamp:      now,
			})
		}

		// Check 6: Security - Docker Socket Mounted
		for _, m := range inspect.Mounts {
			if strings.Contains(m.Source, "docker.sock") || strings.Contains(m.Destination, "docker.sock") {
				securityCount++
				issues = append(issues, Issue{
					ID:             fmt.Sprintf("sec_sock_%s", shortID),
					Category:       CategorySecurity,
					Severity:       SeverityWarning,
					Title:          fmt.Sprintf("Socket Docker montado en '%s'", name),
					Target:         name,
					Description:    "El contenedor tiene acceso al socket de control /var/run/docker.sock del host.",
					RootCause:      "Montaje de volumen del socket del motor Docker, permitiendo control sobre otros contenedores.",
					Recommendation: "Si el contenedor no requiere administrar Docker, elimina el montaje de docker.sock.",
					Timestamp:      now,
				})
				break
			}
		}

		// Check 7: Security - Sensitive Database Ports Exposed on 0.0.0.0 or :: (deduplicated)
		sensitivePorts := map[int]string{
			5432:  "PostgreSQL",
			3306:  "MySQL/MariaDB",
			6379:  "Redis",
			27017: "MongoDB",
		}
		seenExposedPorts := make(map[string]struct{})
		for _, p := range c.Ports {
			if dbName, ok := sensitivePorts[int(p.PrivatePort)]; ok {
				if p.PublicPort > 0 && (p.IP == "0.0.0.0" || p.IP == "::") {
					portKey := fmt.Sprintf("%d:%d", p.PublicPort, p.PrivatePort)
					if _, already := seenExposedPorts[portKey]; already {
						continue
					}
					seenExposedPorts[portKey] = struct{}{}
					securityCount++
					issues = append(issues, Issue{
						ID:             fmt.Sprintf("sec_port_%s_%d", shortID, p.PublicPort),
						Category:       CategorySecurity,
						Severity:       SeverityWarning,
						Title:          fmt.Sprintf("Puerto de %s expuesto en 0.0.0.0 (%d:%d) en '%s'", dbName, p.PublicPort, p.PrivatePort, name),
						Target:         name,
						Description:    fmt.Sprintf("El puerto de %s es accesible públicamente desde cualquier IP.", dbName),
						RootCause:      "Mapeo de puertos sin restricción de interfaz local (0.0.0.0 / :: permite conexiones externas).",
						Recommendation: fmt.Sprintf("Mapea a '127.0.0.1:%d:%d' o utiliza la red interna Docker para comunicar servicios.", p.PublicPort, p.PrivatePort),
						Timestamp:      now,
					})
				}
			}
		}

		// Check 8: Long-Stopped Container (abandoned > 14 days)
		if strings.ToLower(c.State) == "exited" && inspect.State != nil {
			finishedAt := inspect.State.FinishedAt
			if parsedTime, err := time.Parse(time.RFC3339Nano, finishedAt); err == nil {
				if now.Sub(parsedTime) > 14*24*time.Hour {
					issues = append(issues, Issue{
						ID:             fmt.Sprintf("old_stopped_%s", shortID),
						Category:       CategoryContainer,
						Severity:       SeverityInfo,
						Title:          fmt.Sprintf("Contenedor '%s' inactivo desde hace más de 14 días", name),
						Target:         name,
						Description:    fmt.Sprintf("Detenido el %s.", parsedTime.Format("02/01/2006")),
						RootCause:      "Contenedor fuera de servicio conservado en disco.",
						Recommendation: "Si ya no se utiliza, elimínalo con F8 para liberar espacio y recursos.",
						Timestamp:      now,
					})
				}
			}
		}
	}

	report.ContainersRunning = runningCount
	report.ContainersStopped = stoppedCount

	// 3. Storage and Disk Footprint Analysis (avoid double-counting shared image layers)
	du, err := cli.DiskUsage(ctx)
	if err == nil {
		var imgUniqueTotal, imgReclaim int64
		var danglingImgs, unusedImgs int
		for _, img := range du.Images {
			if img == nil {
				continue
			}
			shared := max(int64(0), img.SharedSize)
			unique := max(int64(0), img.Size-shared)
			imgUniqueTotal += unique

			isDangling := len(img.RepoTags) == 0 || isAllNoneTags(img.RepoTags)
			if isDangling {
				danglingImgs++
			}
			if img.Containers == 0 {
				unusedImgs++
				imgReclaim += unique
			}
		}

		imgTotal := du.LayersSize
		if imgTotal <= 0 {
			imgTotal = imgUniqueTotal
		}
		if imgReclaim > imgTotal {
			imgReclaim = imgTotal
		}

		var volTotal, volReclaim int64
		var orphanedVols int
		for _, vol := range du.Volumes {
			if vol != nil && vol.UsageData != nil {
				sz := max(int64(0), vol.UsageData.Size)
				volTotal += sz
				if vol.UsageData.RefCount == 0 {
					volReclaim += sz
					orphanedVols++
				}
			}
		}

		var bcTotal, bcReclaim int64
		for _, bc := range du.BuildCache {
			if bc == nil {
				continue
			}
			sz := max(int64(0), bc.Size)
			bcTotal += sz
			if !bc.InUse {
				bcReclaim += sz
			}
		}

		totalReclaim := imgReclaim + volReclaim + bcReclaim
		totalDocker := imgTotal + volTotal + bcTotal

		report.Storage = StorageAudit{
			ImagesTotalBytes:      imgTotal,
			ImagesReclaimable:     imgReclaim,
			ImagesCount:           len(du.Images),
			DanglingImagesCount:   danglingImgs,
			VolumesTotalBytes:     volTotal,
			VolumesReclaimable:    volReclaim,
			VolumesCount:          len(du.Volumes),
			OrphanedVolumesCount:  orphanedVols,
			BuildCacheTotal:       bcTotal,
			BuildCacheReclaimable: bcReclaim,
			TotalReclaimableBytes: totalReclaim,
			TotalDockerBytes:      totalDocker,
		}

		// Storage issue if more than 5 GB can be reclaimed
		if totalReclaim > 5*1024*1024*1024 {
			sev := SeverityWarning
			if totalReclaim > 20*1024*1024*1024 {
				sev = SeverityCritical
			}
			reclaimBytes := uint64(max(int64(0), totalReclaim))
			issues = append(issues, Issue{
				ID:                 "storage_reclaimable_high",
				Category:           CategoryStorage,
				Severity:           sev,
				Title:              fmt.Sprintf("Espacio recuperable significativo en Docker (%s)", docker.FormatBytes(reclaimBytes)),
				Target:             "Docker Storage",
				Description:        fmt.Sprintf("Docker está reteniendo %s en recursos sin uso.", docker.FormatBytes(reclaimBytes)),
				RootCause:          fmt.Sprintf("Acumulación de %d imágenes sin contenedor (%d dangling), %d volúmenes huérfanos y caché de construcción.", unusedImgs, danglingImgs, orphanedVols),
				Recommendation:     "Pulsa 'c' en AutoDoctor para limpiar imágenes dangling y caché de construcción (de forma segura, sin borrar volúmenes). Para imágenes etiquetadas sin uso revisa 'docker system prune -a'.",
				RemediationCommand: "docker image prune && docker builder prune",
				Timestamp:          now,
			})
		}
	} else {
		issues = append(issues, Issue{
			ID: "storage_audit_failed", Category: CategoryStorage, Severity: SeverityWarning,
			Title: "No se pudo consultar el almacenamiento Docker", Target: "Docker Storage",
			Description:    "El informe no tiene datos suficientes para estimar el espacio usado o recuperable.",
			RootCause:      err.Error(),
			Recommendation: "Vuelve a ejecutar el diagnóstico y comprueba que el daemon Docker responde.",
			Timestamp:      now,
		})
	}

	// 4. Subsystems Status Generation
	storageSev := SeverityOK
	storageSummary := fmt.Sprintf("Espacio Docker optimizado (%s en uso).", docker.FormatBytes(uint64(max(int64(0), report.Storage.TotalDockerBytes))))
	if err != nil {
		storageSev = SeverityWarning
		storageSummary = "No se pudo consultar el almacenamiento Docker."
	} else if report.Storage.TotalReclaimableBytes > 20*1024*1024*1024 {
		storageSev = SeverityCritical
		storageSummary = fmt.Sprintf("%s recuperables en caché e imágenes sin uso.", docker.FormatBytes(uint64(max(int64(0), report.Storage.TotalReclaimableBytes))))
	} else if report.Storage.TotalReclaimableBytes > 5*1024*1024*1024 {
		storageSev = SeverityWarning
		storageSummary = fmt.Sprintf("%s recuperables en imágenes/volúmenes huérfanos.", docker.FormatBytes(uint64(max(int64(0), report.Storage.TotalReclaimableBytes))))
	}

	containersSev := SeverityOK
	containersSummary := fmt.Sprintf("%d contenedores activos y estables.", runningCount)
	if containerListErr != nil {
		containersSev = SeverityCritical
		containersSummary = "No se pudo consultar la lista de contenedores."
	} else if restartLoopCount > 0 || oomCount > 0 || execErrCount > 0 {
		containersSev = SeverityCritical
		containersSummary = fmt.Sprintf("%d con fallo crítico (reinicios/OOM/entrypoint).", restartLoopCount+oomCount+execErrCount)
	} else if unhealthyCount > 0 {
		containersSev = SeverityWarning
		containersSummary = fmt.Sprintf("%d activos (%d unhealthy), %d detenidos.", runningCount, unhealthyCount, stoppedCount)
	} else if stoppedCount > 0 {
		containersSummary = fmt.Sprintf("%d activos, %d detenidos.", runningCount, stoppedCount)
	}

	if opts.TelemetryExposedAddr != "" {
		securityCount++
		issues = append(issues, Issue{
			ID:             "sec_telemetry_no_auth",
			Category:       CategorySecurity,
			Severity:       SeverityWarning,
			Title:          fmt.Sprintf("Endpoint de telemetría (%s) expuesto sin Basic Auth", opts.TelemetryExposedAddr),
			Target:         opts.TelemetryExposedAddr,
			Description:    "El exportador OpenTelemetry/Prometheus escucha en red sin autenticación HTTP Basic Auth configurada.",
			RootCause:      "No se han definido usuarios en 'basic_auth_users' dentro de /etc/dockeretior.conf.",
			Recommendation: "Activa Basic Auth (bcrypt) con 'sudo dockeretior --daemon-ctl set-auth prometheus' o despliega /etc/dockeretior.conf (chmod 600) vía Ansible.",
			Timestamp:      now,
		})
	}

	secSev := SeverityOK
	secSummary := "Aislamiento y configuración de puertos estándar."
	if hasCriticalSecurity {
		secSev = SeverityCritical
		secSummary = fmt.Sprintf("%d alertas de seguridad (incluye riesgo crítico).", securityCount)
	} else if securityCount > 0 {
		secSev = SeverityWarning
		secSummary = fmt.Sprintf("%d advertencias de seguridad identificadas.", securityCount)
	}

	report.Subsystems = []SubsystemStatus{
		{Name: "Docker Engine", Status: engineStatus, Summary: engineSummary},
		{Name: "Contenedores", Status: containersSev, Summary: containersSummary},
		{Name: "Almacenamiento", Status: storageSev, Summary: storageSummary},
		{Name: "Seguridad", Status: secSev, Summary: secSummary},
	}

	// 5. Historical Snapshot & Drift Detection using REAL memory/CPU metrics
	if !opts.DisableHistory {
		histStore := history.LoadHistory(opts.HistoryPath)
		snap := history.Snapshot{
			Timestamp:   now,
			DockerBytes: report.Storage.TotalDockerBytes,
			Containers:  make(map[string]history.ContainerSample, len(containers)),
		}
		for _, c := range containers {
			name := "unnamed"
			if len(c.Names) > 0 {
				name = strings.TrimPrefix(c.Names[0], "/")
			}
			var restarts int
			if insp, ok := inspectByID[c.ID]; ok {
				restarts = insp.RestartCount
			}
			var memUsage uint64
			var cpuPct float64
			if strings.ToLower(c.State) == "running" {
				if metrics, err := cli.FetchContainerMetrics(ctx, c); err == nil && metrics != nil {
					memUsage = metrics.MemUsage
					cpuPct = metrics.CPUPercent
					netErrDrop := metrics.NetRxErrors + metrics.NetTxErrors + metrics.NetRxDropped + metrics.NetTxDropped
					if netErrDrop > 0 {
						shortID := c.ID[:min(12, len(c.ID))]
						issues = append(issues, Issue{
							ID:             fmt.Sprintf("net_err_%s", shortID),
							Category:       CategoryContainer,
							Severity:       SeverityWarning,
							Title:          fmt.Sprintf("Errores o paquetes descartados de red en '%s' (%d)", name, netErrDrop),
							Target:         name,
							Description:    fmt.Sprintf("Se registran %d errores/drops en las interfaces de red del contenedor.", netErrDrop),
							RootCause:      fmt.Sprintf("RX err=%d drop=%d, TX err=%d drop=%d.", metrics.NetRxErrors, metrics.NetRxDropped, metrics.NetTxErrors, metrics.NetTxDropped),
							Recommendation: "Abre el análisis de red del contenedor con [w] (o 'dockeretior --net " + name + "') para inspeccionar conexiones y retransmisiones.",
							Timestamp:      now,
						})
					}
				}
			}
			snap.Containers[name] = history.ContainerSample{
				ID:           c.ID,
				Name:         name,
				MemoryBytes:  memUsage,
				CPUPercent:   cpuPct,
				RestartCount: restarts,
				State:        c.State,
			}
		}
		if containerListErr == nil && err == nil {
			if histErr := histStore.RecordSnapshot(snap); histErr != nil {
				issues = append(issues, Issue{
					ID: "history_write_failed", Category: CategoryHost, Severity: SeverityWarning,
					Title: "No se pudo guardar el histórico", Target: "Histórico local",
					Description:    "Las tendencias de esta auditoría podrían no persistir para próximas ejecuciones.",
					RootCause:      histErr.Error(),
					Recommendation: "Comprueba los permisos y el espacio disponible en ~/.dockeretior.",
					Timestamp:      now,
				})
			}
		}
		trends := histStore.AnalyzeTrends()
		report.Trends = trends

		for _, tr := range trends {
			sev := SeverityInfo
			if tr.IsWarning {
				sev = SeverityWarning
			}
			issues = append(issues, Issue{
				ID:             fmt.Sprintf("trend_%s_%s", tr.Target, tr.Metric),
				Category:       CategoryContainer,
				Severity:       sev,
				Title:          fmt.Sprintf("Tendencia en '%s': %s", tr.Target, tr.ChangeText),
				Target:         tr.Target,
				Description:    fmt.Sprintf("%s varió de %s a %s.", tr.Metric, tr.OldValue, tr.NewValue),
				RootCause:      "Deriva acumulada en el historial de uso.",
				Recommendation: "Monitorea la curva de consumo para anticipar saturaciones o fugas de recursos.",
				Timestamp:      tr.DetectedAt,
			})
		}
	}

	// 6. Calculate Health Score (0 - 100) using exported ComputeHealthScore
	report.HealthScore, report.HealthLabel, report.HealthBadge = ComputeHealthScore(issues)

	// 7. Sort and Select Top 3 Prioritized Actions
	priority := map[Severity]int{
		SeverityCritical: 3,
		SeverityWarning:  2,
		SeverityInfo:     1,
	}
	sort.SliceStable(issues, func(i, j int) bool {
		if priority[issues[i].Severity] != priority[issues[j].Severity] {
			return priority[issues[i].Severity] > priority[issues[j].Severity]
		}
		return issues[i].Category < issues[j].Category
	})

	report.Issues = issues
	if len(issues) > 3 {
		report.TopActions = issues[:3]
	} else {
		report.TopActions = issues
	}

	return report, nil
}

func isAllNoneTags(tags []string) bool {
	for _, t := range tags {
		if t != "<none>:<none>" && t != "" {
			return false
		}
	}
	return true
}
