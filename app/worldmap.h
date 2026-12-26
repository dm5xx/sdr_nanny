// The world with receivers on it: drag, wheel, keys, and groups where they stand close together.
#pragma once
#include <QPainterPath>
#include <QPixmap>
#include <QSet>
#include <QWidget>

struct Receiver {
    QString kind, name, url, place, antenna, snr, why;
    double lat = 0, lon = 0, lo = 0, hi = 0;
    int users = 0, places = 0; // places 0: unknown
    bool open = false;
};

QColor kindColor(const QString &kind);
void drawKind(QPainter &p, const QString &kind, QPointF at, double r, const QColor &color); // a shape of its own for each

class WorldMap : public QWidget {
    Q_OBJECT
public:
    WorldMap();
    void setReceivers(const QList<Receiver> &all);
    void setChosen(const QSet<QString> &urls);
    void zoomBy(double factor, QPointF at);
    void showAll();
    QPointF screen(double lat, double lon) const;

signals:
    void picked(const QList<Receiver> &there);

protected:
    void paintEvent(QPaintEvent *) override;
    void resizeEvent(QResizeEvent *) override;
    void mousePressEvent(QMouseEvent *) override;
    void mouseMoveEvent(QMouseEvent *) override;
    void mouseReleaseEvent(QMouseEvent *) override;
    void wheelEvent(QWheelEvent *) override;
    void keyPressEvent(QKeyEvent *) override;
    bool event(QEvent *) override;

private:
    struct Country {
        QString name;
        QPointF label;
        double from; // zoom of a web map from which on the name is shown
        QPainterPath fine, coarse;
        QRectF box;
    };
    struct Group {
        QPointF at; // on the world
        QList<int> members;
        double radius;
    };
    void moved();
    void regroup();
    void drawWorld(QPainter &p);
    const Group *groupAt(QPointF at) const;
    QPointF toScreen(QPointF world) const { return (world - centre) * zoom + QPointF(width() / 2.0, height() / 2.0); }

    QList<Country> countries;
    QList<Receiver> all;
    QList<QPointF> where; // of all, on the world
    QSet<QString> chosen;
    QList<Group> groups; // of all, for the zoom groupedAt
    double groupedAt = 0;
    QPointF centre{0.5, 0.42}; // the world is the square from 0,0 to 1,1 (Web Mercator)
    double zoom = 0;           // pixels per world
    QPixmap world;             // drawn for the present view, empty after a change
    QRgb worldColor = 0;
    QPointF pressed, last;
    bool dragging = false;
};
