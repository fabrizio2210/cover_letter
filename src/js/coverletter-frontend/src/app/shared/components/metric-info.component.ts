import { Component, ElementRef, HostListener, Input, inject } from '@angular/core';

@Component({
  selector: 'app-metric-info',
  standalone: true,
  template: `
    <span class="metric-info">
      <button
        type="button"
        class="metric-info-button"
        [attr.aria-label]="'Explain ' + label"
        [attr.aria-expanded]="open"
        (click)="toggle()"
        (keydown.escape)="close()"
      >
        i
      </button>
      @if (open) {
        <span class="metric-info-popover" role="note">
          <strong>{{ label }}</strong>
          <span>{{ definition }}</span>
          @if (formula) {
            <span><em>Calculation:</em> {{ formula }}</span>
          }
          @if (source) {
            <span><em>Source:</em> {{ source }}</span>
          }
          @if (action) {
            <span><em>What to do:</em> {{ action }}</span>
          }
        </span>
      }
    </span>
  `,
  styles: [
    `
      .metric-info {
        position: relative;
        display: inline-flex;
        align-items: center;
        vertical-align: middle;
        margin-left: 0.3rem;
      }

      .metric-info-button {
        width: 1.15rem;
        height: 1.15rem;
        padding: 0;
        border: 1px solid #94a3b8;
        border-radius: 999px;
        background: #ffffff;
        color: #475569;
        font-size: 0.7rem;
        font-weight: 700;
        line-height: 1;
        cursor: pointer;
      }

      .metric-info-button:hover,
      .metric-info-button:focus-visible {
        border-color: #3b82f6;
        color: #1d4ed8;
        outline: 2px solid rgba(59, 130, 246, 0.25);
        outline-offset: 1px;
      }

      .metric-info-popover {
        position: absolute;
        top: calc(100% + 0.35rem);
        left: 0;
        z-index: 30;
        display: flex;
        flex-direction: column;
        gap: 0.35rem;
        width: min(280px, 78vw);
        padding: 0.7rem 0.8rem;
        border-radius: 0.6rem;
        background: #0f172a;
        color: #f8fafc;
        font-size: 0.78rem;
        font-weight: 400;
        line-height: 1.35;
        text-align: left;
        box-shadow: 0 10px 30px rgba(15, 23, 42, 0.25);
      }

      .metric-info-popover strong {
        font-size: 0.82rem;
      }

      .metric-info-popover em {
        color: #93c5fd;
        font-style: normal;
        font-weight: 600;
      }
    `,
  ],
})
export class MetricInfoComponent {
  @Input({ required: true }) label!: string;
  @Input({ required: true }) definition!: string;
  @Input() formula = '';
  @Input() source = '';
  @Input() action = '';

  open = false;

  private readonly host = inject(ElementRef<HTMLElement>);

  @HostListener('document:click', ['$event'])
  onDocumentClick(event: MouseEvent): void {
    if (this.open && !this.host.nativeElement.contains(event.target as Node)) {
      this.open = false;
    }
  }

  @HostListener('document:keydown.escape')
  onEscape(): void {
    this.open = false;
  }

  toggle(): void {
    this.open = !this.open;
  }

  close(): void {
    this.open = false;
  }
}
