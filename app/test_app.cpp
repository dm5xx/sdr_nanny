// The real window against the real engine with simulated receivers. SDR_NANNY_ENGINE names the engine.
// SDR_NANNY_SHOTS=<folder> also saves pictures of the pages.
#include <QApplication>
#include <QComboBox>
#include <QLineEdit>
#include <QSettings>
#include <QStyleFactory>
#include <QStandardPaths>
#include <QTcpServer>
#include <QTcpSocket>
#include <QTemporaryDir>
#include <QTest>

#include "mainwindow.h"
#include "theme.h"

class TestApp : public QObject {
    Q_OBJECT
    QTemporaryDir dir;

    QString conf() const { return dir.filePath("sdr-nanny.conf"); }
    void write(const QByteArray &text) {
        QFile f(conf());
        QVERIFY(f.open(QIODevice::WriteOnly));
        f.write(text);
    }
    QByteArray read() {
        QFile f(conf());
        return f.open(QIODevice::ReadOnly) ? f.readAll() : QByteArray();
    }
    QStringList args() const { return {"-sim", "-config", conf(), "-ip", "127.0.0.1", "-port", port, "-web", ""}; }
    static QString pill(MainWindow &w) {
        for (auto p : w.findChildren<Pill *>())
            if (p->height() == 28 || p->sizeHint().height() == 28)
                return p->text();
        return {};
    }
    static QPushButton *button(QWidget &w, const QString &text) {
        for (auto b : w.findChildren<QPushButton *>())
            if (b->text() == text)
                return b;
        return nullptr;
    }
    static void shot(QWidget &w, const QString &name) {
        if (const auto d = qEnvironmentVariable("SDR_NANNY_SHOTS"); !d.isEmpty()) {
            QTest::qWait(300);
            QVERIFY(w.grab().save(d + "/" + name + ".png"));
        }
    }
    static void end(MainWindow &w) {
        w.ask = [](const QString &) { return true; };
        w.close();
        QTRY_VERIFY_WITH_TIMEOUT(!w.isVisible(), 12000);
    }
    QString port;

private slots:
    void init() {
        QTcpServer s;
        QVERIFY(s.listen(QHostAddress::LocalHost));
        port = QString::number(s.serverPort());
    }

    void formats() {
        QCOMPARE(frequency(14074000), "14.074,000 kHz");
        QCOMPARE(frequency(475200.4), "475,200 kHz");
        QCOMPARE(frequency(1999999.6), "2.000,000 kHz");
        QCOMPARE(sUnits(-73, 14e6), "S9");
        QCOMPARE(sUnits(-53, 14e6), "S9+20");
        QCOMPARE(sUnits(-79, 7e6), "S8");
        QCOMPARE(sUnits(-150, 7e6), "S0");
        QCOMPARE(sUnits(-93, 50e6), "S9");
    }

    void receivesAndSetsGain() {
        write("");
        MainWindow w(args());
        w.show();
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 20000);
        auto card = w.findChild<SourceCard *>();
        QVERIFY(card);
        auto slider = card->findChild<QSlider *>();
        auto automatic = card->findChild<Toggle *>();
        QVERIFY(automatic->isChecked());
        shot(w, "overview");
        slider->setValue(7);
        QTest::qWait(2500); // longer than the page holds the user's value: now it comes from the engine
        QCOMPARE(slider->value(), 7);
        QVERIFY(!automatic->isChecked());
        automatic->click();
        QTest::qWait(2500);
        QVERIFY(automatic->isChecked());
        end(w);
    }

    // A client opens a slice the way AetherSDR does.
    void showsSlices() {
        write("");
        MainWindow w(args());
        w.show();
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 20000);
        QTcpSocket c;
        c.connectToHost("127.0.0.1", port.toUShort());
        QVERIFY(c.waitForConnected(3000));
        QByteArray got;
        c.write("C1|client program AetherSDR\nC2|client gui\nC3|display panafall create x=800 y=300\n");
        QTRY_VERIFY((got += c.readAll()).contains("\nR3|0|"));
        QTRY_VERIFY((got += c.readAll()).indexOf('\n', got.indexOf("\nR3|0|") + 1) > 0);
        const auto pan = got.mid(got.indexOf("\nR3|0|") + 6).split(',').first();
        c.write("C4|slice create pan=" + pan + " freq=14.074 rxant=RX888 mode=USB\n");
        QTRY_VERIFY_WITH_TIMEOUT(w.findChild<QLabel *>("letter"), 8000);
        QCOMPARE(w.findChild<QLabel *>("dial")->text(), "14.074,000 kHz");
        shot(w, "slices");
        int n = 0;
        w.ask = [&](const QString &q) { n += q.contains("verbunden"); return false; };
        w.close();
        QCOMPARE(n, 1); // a connected program is not cut off without a question
        c.disconnectFromHost();
        QTRY_VERIFY_WITH_TIMEOUT(!w.findChild<QLabel *>("letter"), 15000);
        end(w);
    }

    void savesAndRestarts() {
        write("# mein Kommentar\r\nrx888-gain = 3   # dB\r\n");
        MainWindow w(args());
        w.show();
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 20000);
        w.open(1);
        auto gain = w.findChild<QLineEdit *>("rx888-gain");
        QVERIFY(gain);
        QCOMPARE(gain->text(), "3");
        auto save = button(w, "Speichern und neu starten");
        QVERIFY(!save->isEnabled());

        gain->setText("laut"); // refused, nothing is written
        save->click();
        QVERIFY(read().contains("rx888-gain = 3"));
        shot(w, "refused");

        gain->setText("9");
        auto port = w.findChild<QComboBox *>("ftdx10");
        port->setEditText("COM99");
        w.findChild<Toggle *>("ftdx10-tx")->click();
        QString asked;
        w.ask = [&](const QString &q) { asked = q; return false; };
        save->click();
        QVERIFY(asked.contains("FTDX10"));
        QVERIFY(!read().contains("COM99"));

        w.findChild<Toggle *>("ftdx10-tx")->click();
        asked.clear();
        save->click();
        QVERIFY(asked.isEmpty());
        const auto text = read();
        QVERIFY(text.contains("rx888-gain = 9") && text.contains("# dB") && text.contains("# mein Kommentar"));
        QVERIFY(text.contains("ftdx10 = COM99") && !text.contains("ftdx10-tx"));
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 25000);
        w.open(0);
        QTRY_VERIFY(button(w, "Übersicht")->isChecked());
        shot(w, "transceiver");
        end(w);
    }

    void repairsABadConfiguration() {
        write("quatsch = 1\n");
        MainWindow w(args());
        w.show();
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Angehalten", 10000);
        bool shown = false;
        for (auto l : w.findChildren<QLabel *>())
            shown |= l->isVisible() && l->text().contains("quatsch");
        QVERIFY(shown);
        shot(w, "error");
        w.open(1);
        button(w, "Speichern und neu starten")->click();
        QVERIFY(read().contains("#quatsch = 1"));
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 20000);
        end(w);
    }

    // One click on X is enough, also when the engine is not running. A stray word must not start an engine we do not control.
    void closesWhileStopped() {
        write("");
        MainWindow w(args() + QStringList{"unsinn"});
        w.show();
        QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Angehalten", 5000);
        w.close();
        QTRY_VERIFY_WITH_TIMEOUT(!w.isVisible(), 2000);
    }

    // This program plays an engine that fails while it ends.
    void tellsWhenTheEngineFailsToEnd() {
        const auto real = qgetenv("SDR_NANNY_ENGINE");
        qputenv("SDR_NANNY_ENGINE", QCoreApplication::applicationFilePath().toUtf8());
        {
            MainWindow w({});
            w.show();
            QTRY_COMPARE_WITH_TIMEOUT(pill(w), "Bereit für AetherSDR", 5000);
            QString told;
            w.tell = [&](const QString &s) { told = s; };
            w.close();
            QTRY_VERIFY_WITH_TIMEOUT(!w.isVisible(), 5000);
            QVERIFY(told.contains("auf Empfang"));
        }
        qputenv("SDR_NANNY_ENGINE", real);
    }

    void asksBeforeLosingChanges() {
        write("");
        MainWindow w(args());
        w.show();
        w.open(1);
        w.findChild<QLineEdit *>("call")->setText("TEST");
        int n = 0;
        w.ask = [&](const QString &) { n++; return false; };
        w.close();
        QCOMPARE(n, 1);
        QVERIFY(w.isVisible());
        for (int i = 0; auto b : w.findChildren<QPushButton *>("tab")) {
            b->click();
            shot(w, QString("settings%1").arg(i++));
        }
        w.open(2);
        shot(w, "log");
        end(w);
    }
};

int main(int argc, char **argv) {
    if (argc > 1 && !qstrcmp(argv[1], "-describe"))
        return puts("{}") < 0;
    if (argc > 1 && !qstrcmp(argv[1], "-app")) {
        puts("{\"Info\":{\"Name\":\"x\",\"Online\":true}}");
        fflush(stdout);
        while (getchar() != EOF) {
        }
        return 3;
    }
    QApplication app(argc, argv);
    QStandardPaths::setTestModeEnabled(true);
    QTemporaryDir store; // not the user's window position
    QSettings::setDefaultFormat(QSettings::IniFormat);
    QSettings::setPath(QSettings::IniFormat, QSettings::UserScope, store.path());
    QApplication::setStyle(QStyleFactory::create("Fusion"));
    Theme::apply();
    TestApp t;
    return QTest::qExec(&t, argc, argv);
}
#include "test_app.moc"
