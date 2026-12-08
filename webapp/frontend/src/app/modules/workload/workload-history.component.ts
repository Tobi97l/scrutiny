import { ChangeDetectionStrategy, Component, computed, inject, input, linkedSignal, signal } from '@angular/core';
import { rxResource } from '@angular/core/rxjs-interop';
import { ApexOptions, NgApexchartsModule } from 'ng-apexcharts';
import { WorkloadHistoryRange, WorkloadInterval, WorkloadResolution, WorkloadTimeRange } from 'app/core/models/workload-insight-model';
import { FileSizePipe } from '../../shared/file-size.pipe';
import { WorkloadService } from './workload.service';

const directions = [
    { key: 'read', label: 'Read', field: 'read_bytes', dash: 0 },
    { key: 'write', label: 'Write', field: 'write_bytes', dash: 5 },
] as const;
type Direction = (typeof directions)[number]['key'] | 'both';
type DetailDuration = 'hour' | 'day' | 'month' | 'year';
interface WorkloadDetail {
    durationKey: DetailDuration;
    range: WorkloadHistoryRange;
}

const detailDurations: Partial<Record<WorkloadResolution, DetailDuration>> = { hour: 'hour', day: 'day', month: 'month', year: 'year' };
const displayTime = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' });
const displayTimeWithOffset = new Intl.DateTimeFormat(undefined, {
    year: 'numeric',
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    timeZoneName: 'shortOffset',
});

@Component({
    selector: 'workload-history',
    imports: [NgApexchartsModule],
    changeDetection: ChangeDetectionStrategy.OnPush,
    styles: [
        `
            :host {
                display: block;
                --workload-chart-text: #475569;
                --workload-chart-grid: #cbd5e1;
                --workload-chart-read: #087c91;
                --workload-chart-write: #665ad1;
                --workload-chart-read-line: #08485d;
                --workload-chart-write-line: #3c268b;
            }

            :host-context(.treo-theme-dark) {
                --workload-chart-text: #cbd5e1;
                --workload-chart-grid: #475569;
                --workload-chart-read: #40b7cf;
                --workload-chart-write: #a097ed;
                --workload-chart-read-line: #9ce8f6;
                --workload-chart-write-line: #e5dcff;
            }

            .workload-history-controls {
                display: flex;
                flex-wrap: wrap;
                align-items: center;
                gap: 0.5rem 1rem;
            }

            .workload-history-filter {
                border: 1px solid var(--workload-chart-grid);
                border-radius: 0.375rem;
                padding: 0.375rem 0.625rem;
                color: inherit;
                background-color: inherit;
            }

            :host-context(.treo-theme-dark) .workload-history-filter {
                color-scheme: dark;
            }

            .workload-history-navigation {
                display: flex;
                flex-wrap: wrap;
                align-items: center;
                gap: 0.5rem 1rem;
                margin-bottom: 1rem;
            }

            .workload-history-back {
                cursor: pointer;
            }

            :host ::ng-deep .workload-history-drillable .apexcharts-bar-area {
                cursor: pointer;
            }

            .workload-history-legend {
                display: flex;
                flex-wrap: wrap;
                gap: 0.5rem 1.25rem;
                padding: 0;
                margin: 0 0 0.5rem;
                list-style: none;
            }

            .workload-history-key {
                display: inline-flex;
                align-items: center;
                gap: 0.4rem;

                &::before {
                    content: '';
                    width: 0.625rem;
                    height: 0.625rem;
                    border-radius: 2px;
                    background: var(--swatch);
                }
            }

            .workload-history-key--read {
                --swatch: var(--workload-chart-read);
            }

            .workload-history-key--write {
                --swatch: var(--workload-chart-write);
            }

            .workload-history-key--total::before {
                width: 0.9rem;
                height: 0;
                border-top: 2px solid var(--swatch);
                border-radius: 0;
                background: transparent;
            }

            .workload-history-key--read.workload-history-key--total {
                --swatch: var(--workload-chart-read-line);
            }

            .workload-history-key--write.workload-history-key--total {
                --swatch: var(--workload-chart-write-line);
            }

            .workload-history-key--write.workload-history-key--total::before {
                border-top-style: dashed;
            }
        `,
    ],
    templateUrl: './workload-history.component.html',
})
export class WorkloadHistoryComponent {
    private readonly service = inject(WorkloadService);
    private readonly fileSize = new FileSizePipe();
    readonly direction = signal<Direction>('both');
    readonly deviceId = input.required<string>();
    readonly deviceTitle = input.required<string>();
    readonly durationKey = input.required<string>();

    private readonly detailStack = linkedSignal({
        source: () => ({ deviceId: this.deviceId(), durationKey: this.durationKey() }),
        computation: (): WorkloadDetail[] => [],
    });
    readonly detail = computed(() => this.detailStack().at(-1));
    private readonly overviewHistory = rxResource({
        params: () => ({ deviceId: this.deviceId(), durationKey: this.durationKey() }),
        stream: ({ params }) => this.service.getWorkloadHistory(params.deviceId, params.durationKey),
    });
    private readonly detailHistory = rxResource({
        params: () => {
            const detail = this.detail();
            return detail ? { deviceId: this.deviceId(), detail } : undefined;
        },
        stream: ({ params }) => this.service.getWorkloadHistory(params.deviceId, params.detail.durationKey, params.detail.range),
    });
    readonly history = computed(() => (this.detail() ? this.detailHistory : this.overviewHistory));

    readonly chart = computed(() => {
        const history = this.history();
        if (!history.hasValue()) return null;
        const intervals = history.value();
        if (!intervals.length) return null;

        const selected = this.direction();
        const visible = directions
            .filter(({ key }) => selected === 'both' || key === selected)
            .map((direction) => {
                const values = intervals.map((interval) => interval[direction.field] ?? null);
                let total: number | null = null;
                const cumulative = values.map((value) => {
                    if (value !== null) total = (total ?? 0) + value;
                    return total;
                });
                return {
                    ...direction,
                    barName: `${direction.label} per interval`,
                    lineName: `${direction.label} total`,
                    values,
                    cumulative,
                    total: cumulative.at(-1),
                };
            });
        const measured = visible.filter((item) => item.total !== null);
        const total = measured.length ? measured.reduce((sum, item) => sum + item.total, 0) : null;
        const openable = intervals.filter((interval) => detailDurations[interval.resolution]);
        const displaySlot = this.intervalDateFormatter(intervals);
        const axisLabels = { formatter: (bytes: number) => this.formatBytes(Math.round(bytes)) };
        const yaxis: ApexOptions['yaxis'] = [
            { seriesName: measured.map((item) => item.barName), title: { text: 'Data per interval' }, min: 0, forceNiceScale: true, labels: axisLabels },
            { seriesName: measured.map((item) => item.lineName), opposite: true, title: { text: 'Cumulative data' }, min: 0, forceNiceScale: true, labels: axisLabels },
        ];
        const options: ApexOptions = {
            chart: {
                type: 'line',
                height: 320,
                foreColor: 'var(--workload-chart-text)',
                toolbar: { show: false },
                zoom: { enabled: false },
                animations: { enabled: false },
                events: {
                    dataPointSelection: (_, _chart, point) => {
                        if (point && point.seriesIndex >= 0 && point.seriesIndex < measured.length) {
                            const interval = intervals[point.dataPointIndex];
                            if (interval) this.openInterval(interval);
                        }
                    },
                },
            },
            series: [
                ...measured.map((item) => ({ name: item.barName, type: 'column', data: item.values })),
                ...measured.map((item) => ({ name: item.lineName, type: 'line', data: item.cumulative })),
            ],
            colors: [...measured.map(({ key }) => `var(--workload-chart-${key})`), ...measured.map(({ key }) => `var(--workload-chart-${key}-line)`)],
            stroke: { width: [...measured.map(() => 0), ...measured.map(() => 3)], curve: 'straight', dashArray: [...measured.map(() => 0), ...measured.map((item) => item.dash)] },
            markers: { size: [...measured.map(() => 0), ...measured.map(() => 3)] },
            grid: { borderColor: 'var(--workload-chart-grid)', strokeDashArray: 3 },
            plotOptions: { bar: { columnWidth: '70%' } },
            xaxis: {
                type: 'category',
                categories: intervals.map((item) => item.start),
                tickAmount: 6,
                tickPlacement: 'between',
                labels: {
                    formatter: (value) => {
                        const date = new Date(value);
                        return Number.isNaN(date.getTime()) ? '' : displaySlot.format(date);
                    },
                },
                tooltip: { enabled: false },
            },
            yaxis,
            responsive: [
                {
                    breakpoint: 600,
                    options: {
                        chart: { height: 280 },
                        xaxis: { tickAmount: 3 },
                        yaxis: yaxis.map((axis) => ({ ...axis, title: { text: '' } })),
                    },
                },
            ],
            tooltip: {
                shared: true,
                intersect: false,
                hideEmptySeries: false,
                x: {
                    formatter: (_, { dataPointIndex }) => {
                        const item = intervals[dataPointIndex];
                        return item ? this.formatRange(item) : '';
                    },
                },
                y: { formatter: (value) => this.formatBytes(value) },
            },
            legend: { show: false },
        };
        return { options, visible, total, openable };
    });

    private intervalDateFormatter(intervals: WorkloadInterval[]): Intl.DateTimeFormat {
        const { resolution } = intervals[0];
        let dateOptions: Intl.DateTimeFormatOptions;
        switch (resolution) {
            case 'five_minutes':
            case 'hour': {
                const startOffset = new Date(intervals[0].start).getTimezoneOffset();
                const crossesClockChange = new Date(intervals.at(-1).end).getTimezoneOffset() !== startOffset;
                dateOptions = { hour: '2-digit', minute: '2-digit', timeZoneName: crossesClockChange ? 'shortOffset' : undefined };
                break;
            }
            case 'day':
                dateOptions = { month: 'short', day: 'numeric' };
                break;
            case 'month':
                dateOptions = { month: 'short', year: '2-digit' };
                break;
            default:
                dateOptions = { year: 'numeric' };
        }
        return new Intl.DateTimeFormat(undefined, dateOptions);
    }

    changeDirection(value: string): void {
        this.direction.set(value === 'read' || value === 'write' ? value : 'both');
    }

    openSelectedInterval(start: string): void {
        const interval = this.chart()?.openable.find((item) => item.start === start);
        if (interval) this.openInterval(interval);
    }

    private openInterval(interval: WorkloadInterval): void {
        const durationKey = detailDurations[interval.resolution];
        const baseline = this.overviewHistory.value()?.[0]?.start;
        if (!durationKey || !baseline) return;
        const { start, end } = interval;
        this.detailStack.update((stack) => [...stack, { durationKey, range: { start, end, baseline_start: baseline } }]);
    }

    back(): void {
        this.detailStack.update((stack) => stack.slice(0, -1));
    }

    formatRange(interval: WorkloadTimeRange): string {
        const start = new Date(interval.start);
        const end = new Date(interval.end);
        if (start.getTimezoneOffset() !== end.getTimezoneOffset()) {
            return `${displayTimeWithOffset.format(start)} – ${displayTimeWithOffset.format(end)}`;
        }
        return displayTime.formatRange(start, end);
    }

    formatBytes(value: number | null): string {
        return value == null ? 'No data' : this.fileSize.transform(value, true);
    }
}
