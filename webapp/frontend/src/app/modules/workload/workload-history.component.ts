import { ChangeDetectionStrategy, Component, computed, inject, input } from '@angular/core';
import { rxResource } from '@angular/core/rxjs-interop';
import { ApexOptions, NgApexchartsModule } from 'ng-apexcharts';
import { WorkloadService } from './workload.service';

const readSeries = 'Read commands';
const writeSeries = 'Write commands';
const totalSeries = 'Observed total';
const commandNumber = new Intl.NumberFormat();
const axisNumber = new Intl.NumberFormat(undefined, { notation: 'compact', maximumFractionDigits: 1 });
const displayTime = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' });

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
                --workload-chart-total: #9a610c;
            }

            :host-context(.treo-theme-dark) {
                --workload-chart-text: #cbd5e1;
                --workload-chart-grid: #475569;
                --workload-chart-read: #40b7cf;
                --workload-chart-write: #a097ed;
                --workload-chart-total: #edb665;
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
                height: 3px;
                background: var(--workload-chart-total);
            }
        `,
    ],
    templateUrl: './workload-history.component.html',
})
export class WorkloadHistoryComponent {
    private readonly service = inject(WorkloadService);
    readonly deviceId = input.required<string>();
    readonly deviceTitle = input.required<string>();
    readonly durationKey = input.required<string>();

    readonly history = rxResource({
        params: () => ({ deviceId: this.deviceId(), durationKey: this.durationKey() }),
        stream: ({ params }) => this.service.getWorkloadHistory(params.deviceId, params.durationKey),
    });

    readonly chart = computed(() => {
        if (!this.history.hasValue()) return null;
        const intervals = this.history.value();
        if (!intervals.length) return null;

        let totalReads = 0;
        let totalWrites = 0;
        const reads = intervals.map((item) => item.read_commands);
        const writes = intervals.map((item) => item.write_commands);
        const total = intervals.map((item) => {
            totalReads += item.read_commands ?? 0;
            totalWrites += item.write_commands ?? 0;
            return totalReads + totalWrites;
        });
        const displaySlot = this.intervalDateFormatter(new Date(intervals[0].start), new Date(intervals.at(-1).end));
        const axisLabels = { formatter: (count: number) => axisNumber.format(count) };
        const yaxis: ApexOptions['yaxis'] = [
            { seriesName: [readSeries, writeSeries], title: { text: 'Commands per interval' }, min: 0, forceNiceScale: true, labels: axisLabels },
            { seriesName: totalSeries, opposite: true, title: { text: 'Observed total' }, min: 0, forceNiceScale: true, labels: axisLabels },
        ];
        const options: ApexOptions = {
            chart: {
                type: 'line',
                height: 320,
                foreColor: 'var(--workload-chart-text)',
                toolbar: { show: false },
                zoom: { enabled: false },
                animations: { enabled: false },
            },
            series: [
                { name: readSeries, type: 'column', data: reads },
                { name: writeSeries, type: 'column', data: writes },
                { name: totalSeries, type: 'line', data: total },
            ],
            colors: ['var(--workload-chart-read)', 'var(--workload-chart-write)', 'var(--workload-chart-total)'],
            stroke: { width: [0, 0, 3], curve: 'straight' },
            markers: { size: [0, 0, 3] },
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
                        return item ? displayTime.formatRange(new Date(item.start), new Date(item.end)) : '';
                    },
                },
                y: { formatter: (value) => (value == null ? 'No data' : commandNumber.format(value)) },
            },
            legend: { show: false },
        };
        return {
            options,
            totalReads: reads.some((count) => count !== null) ? totalReads : null,
            totalWrites: writes.some((count) => count !== null) ? totalWrites : null,
            totalCommands: totalReads + totalWrites,
        };
    });

    private intervalDateFormatter(start: Date, stop: Date): Intl.DateTimeFormat {
        const days = (stop.getTime() - start.getTime()) / 86_400_000;
        const dateOptions: Intl.DateTimeFormatOptions =
            days <= 1
                ? { hour: '2-digit', minute: '2-digit' }
                : days <= 31
                  ? { month: 'short', day: 'numeric' }
                  : days <= 366
                    ? { month: 'short', year: '2-digit' }
                    : { year: 'numeric' };
        return new Intl.DateTimeFormat(undefined, dateOptions);
    }

    formatCount(value: number): string {
        return commandNumber.format(value);
    }
}
